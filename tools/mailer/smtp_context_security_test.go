package mailer

import (
	"bufio"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/smtp"
	"net/textproto"
	"strings"
	"testing"
	"time"
)

func TestSMTPContextRejectsUntrustedTLS(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer server.Close()
	addr := server.Listener.Addr().(*net.TCPAddr)
	client := &SMTPClient{Host: addr.IP.String(), Port: addr.Port, TLS: true}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	err := client.SendContext(ctx, smtpContextMessage())
	var verifyErr *tls.CertificateVerificationError
	if !errors.As(err, &verifyErr) {
		t.Fatalf("expected TLS certificate verification failure, got %v", err)
	}
}

func TestSMTPContextRejectsInsecureRemoteAuth(t *testing.T) {
	server := &smtp.ServerInfo{Name: "mail.example.test", TLS: false, Auth: []string{"PLAIN", "LOGIN"}}
	for _, auth := range []smtp.Auth{
		smtp.PlainAuth("", "fixture-user", "fixture-secret", server.Name),
		&smtpLoginAuth{"fixture-user", "fixture-secret"},
	} {
		if _, payload, err := auth.Start(server); err == nil || len(payload) != 0 {
			t.Fatal("SMTP authentication exposed credentials without TLS")
		}
	}
}

func TestSMTPContextBoundsBufferedInput(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	m := smtpContextMessage()
	m.Text = strings.Repeat("a", smtpMaxBufferedInput+1)
	if _, err := newSMTPInputBudget(m); !errors.Is(err, errSMTPInputLimit) {
		t.Fatalf("oversized body was not rejected: %v", err)
	}
	budget := &smtpInputBudget{remaining: 4}
	if got, err := io.ReadAll(budget.reader(ctx, strings.NewReader("abcd"))); err != nil || string(got) != "abcd" {
		t.Fatalf("exact allowance failed: %q %v", got, err)
	}
	if _, err := io.ReadAll(budget.reader(ctx, strings.NewReader("e"))); !errors.Is(err, errSMTPInputLimit) {
		t.Fatalf("aggregate attachment overflow was not rejected: %v", err)
	}
	cancel()
	if _, err := (&smtpInputBudget{remaining: 4}).reader(ctx, strings.NewReader("")).Read(make([]byte, 1)); !errors.Is(err, context.Canceled) {
		t.Fatalf("attachment reader ignored cancellation: %v", err)
	}
}

// stallSMTP runs a local test peer that deliberately withholds a reply at
// the selected protocol stage. All waits are bounded by the socket deadline.
func stallSMTP(conn net.Conn, stage string, reached chan<- struct{}) error {
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(20 * time.Second))
	reader := textproto.NewReader(bufio.NewReader(conn))
	reply := func(line string) error {
		_, err := fmt.Fprint(conn, line+"\r\n")
		return err
	}
	if stage == "TLS" {
		var hello [1]byte
		if _, err := io.ReadFull(conn, hello[:]); err != nil {
			return err
		}
		close(reached)
		_, err := io.Copy(io.Discard, conn)
		return err
	}
	if err := reply("220 fixture ESMTP"); err != nil {
		return err
	}
	for {
		line, err := reader.ReadLine()
		if err != nil {
			return err
		}
		switch {
		case strings.HasPrefix(line, "EHLO "):
			if stage == "STARTTLS" {
				err = reply("250-fixture\r\n250 STARTTLS")
			} else {
				err = reply("250 fixture")
			}
		case strings.HasPrefix(line, "MAIL FROM:"), strings.HasPrefix(line, "RCPT TO:"):
			err = reply("250 ok")
		case line == "STARTTLS":
			if err := reply("220 ready for TLS"); err != nil {
				return err
			}
			var hello [1]byte
			if _, err := io.ReadFull(reader.R, hello[:]); err != nil {
				return err
			}
			close(reached)
			_, err := io.Copy(io.Discard, conn)
			return err
		case line == "DATA":
			if err := reply("354 send data"); err != nil {
				return err
			}
			if _, err := reader.ReadDotBytes(); err != nil {
				return err
			}
			if stage == "DATA" {
				close(reached)
				_, err := io.Copy(io.Discard, conn)
				return err
			}
			err = reply("250 accepted")
		case line == "QUIT":
			close(reached)
			_, err := io.Copy(io.Discard, conn)
			return err
		default:
			return fmt.Errorf("unexpected SMTP command %q", line)
		}
		if err != nil {
			return err
		}
	}
}

func TestSMTPContextCancelsProtocolStages(t *testing.T) {
	for _, stage := range []string{"TLS", "STARTTLS", "DATA", "QUIT"} {
		t.Run(stage, func(t *testing.T) {
			listener, client := smtpContextFixture(t)
			client.TLS = stage == "TLS"
			reached := make(chan struct{})
			serverDone := make(chan error, 1)
			go func() {
				conn, err := listener.Accept()
				if err != nil {
					serverDone <- err
					return
				}
				serverDone <- stallSMTP(conn, stage, reached)
			}()
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			result := make(chan error, 1)
			go func() { result <- client.SendContext(ctx, smtpContextMessage()) }()
			select {
			case <-reached:
			case err := <-result:
				t.Fatalf("send exited before %s: %v", stage, err)
			case <-ctx.Done():
				t.Fatalf("peer never reached %s", stage)
			}
			if stage != "QUIT" {
				cancel()
			}
			select {
			case err := <-result:
				if stage == "QUIT" {
					if err != nil {
						t.Fatalf("accepted DATA became a failed send: %v", err)
					}
				} else if !errors.Is(err, context.Canceled) {
					t.Fatalf("expected cancellation at %s, got %v", stage, err)
				}
			case <-time.After(5 * time.Second):
				t.Fatalf("send remained blocked at %s", stage)
			}
			select {
			case err := <-serverDone:
				if timeout, ok := err.(net.Error); ok && timeout.Timeout() {
					t.Fatal("peer socket closed only by watchdog")
				}
			case <-time.After(5 * time.Second):
				t.Fatal("peer did not observe socket closure")
			}
		})
	}
}
