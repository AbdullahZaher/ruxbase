package mailer

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"net"
	"net/mail"
	"net/textproto"
	"strconv"
	"strings"
	"testing"
	"time"
)

func smtpContextFixture(t *testing.T) (net.Listener, *SMTPClient) {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	return listener, &SMTPClient{Host: "127.0.0.1", Port: listener.Addr().(*net.TCPAddr).Port}
}

func smtpContextMessage() *Message {
	return &Message{
		From:    mail.Address{Address: "sender@example.test"},
		To:      []mail.Address{{Address: "to@example.test"}},
		Cc:      []mail.Address{{Address: "cc@example.test"}},
		Bcc:     []mail.Address{{Address: "bcc@example.test"}},
		Subject: "context delivery",
		Text:    "test body",
	}
}

func TestSMTPContextCancelsBlockedGreeting(t *testing.T) {
	listener, client := smtpContextFixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	connected := make(chan struct{})
	serverDone := make(chan error, 1)
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			serverDone <- err
			return
		}
		defer conn.Close()
		_ = conn.SetDeadline(time.Now().Add(20 * time.Second))
		close(connected)
		// Never send a greeting. Cancellation must close the actual socket.
		var b [1]byte
		_, err = conn.Read(b[:])
		serverDone <- err
	}()

	result := make(chan error, 1)
	go func() { result <- client.SendContext(ctx, smtpContextMessage()) }()
	select {
	case <-connected:
	case <-ctx.Done():
		t.Fatal("SMTP connection was not established")
	}
	cancel()
	select {
	case err := <-result:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected cancellation, got %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("canceled SMTP send did not return")
	}
	select {
	case err := <-serverDone:
		if err == nil {
			t.Fatal("SMTP socket remained writable after cancellation")
		}
		if timeout, ok := err.(net.Error); ok && timeout.Timeout() {
			t.Fatal("socket closed only by the fixture watchdog")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("server did not observe socket closure")
	}
}

type smtpContextResult struct {
	recipients []string
	mime       []byte
	err        error
}

func serveSMTPContextFixture(listener net.Listener) smtpContextResult {
	var result smtpContextResult
	conn, err := listener.Accept()
	if err != nil {
		result.err = err
		return result
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(20 * time.Second))
	reader := textproto.NewReader(bufio.NewReader(conn))
	reply := func(line string) error {
		_, err := fmt.Fprint(conn, line+"\r\n")
		return err
	}
	if err := reply("220 test ESMTP"); err != nil {
		result.err = err
		return result
	}
	for {
		line, err := reader.ReadLine()
		if err != nil {
			result.err = err
			return result
		}
		upper := strings.ToUpper(line)
		switch {
		case strings.HasPrefix(upper, "EHLO "), strings.HasPrefix(upper, "HELO "):
			err = reply("250 test")
		case strings.HasPrefix(upper, "MAIL FROM:"):
			err = reply("250 sender ok")
		case strings.HasPrefix(upper, "RCPT TO:"):
			result.recipients = append(result.recipients, line)
			err = reply("250 recipient ok")
		case upper == "DATA":
			if err = reply("354 end with dot"); err == nil {
				result.mime, err = reader.ReadDotBytes()
			}
			if err == nil {
				err = reply("250 accepted")
			}
		case upper == "QUIT":
			result.err = reply("221 bye")
			return result
		default:
			result.err = fmt.Errorf("unexpected SMTP command %q", line)
			return result
		}
		if err != nil {
			result.err = err
			return result
		}
	}
}

func TestSMTPContextPreservesEnvelopeAndMIME(t *testing.T) {
	listener, client := smtpContextFixture(t)
	result := make(chan smtpContextResult, 1)
	go func() { result <- serveSMTPContextFixture(listener) }()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	calls := 0
	client.OnSend().BindFunc(func(e *SendEvent) error {
		calls++
		e.Message.Subject = "hooked subject"
		return e.Next()
	})
	if err := client.SendContext(ctx, smtpContextMessage()); err != nil {
		t.Fatal(err)
	}
	select {
	case received := <-result:
		if received.err != nil {
			t.Fatal(received.err)
		}
		if calls != 1 || len(received.recipients) != 3 {
			t.Fatalf("hooks=%d recipients=%s", calls, strings.Join(received.recipients, ","))
		}
		for _, address := range []string{"to@example.test", "cc@example.test", "bcc@example.test"} {
			if !strings.Contains(strings.Join(received.recipients, " "), address) {
				t.Fatalf("missing recipient %s", address)
			}
		}
		message, err := mail.ReadMessage(strings.NewReader(string(received.mime)))
		if err != nil {
			t.Fatal(err)
		}
		if message.Header.Get("Subject") != "hooked subject" || message.Header.Get("Bcc") != "" {
			t.Fatal("SMTP MIME headers were not preserved safely")
		}
	case <-ctx.Done():
		t.Fatal("SMTP fixture did not finish")
	}
}

func TestMailerSendContextPreCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	for i, client := range []Mailer{&SMTPClient{}, &Sendmail{}} {
		t.Run(strconv.Itoa(i), func(t *testing.T) {
			if err := SendContext(ctx, client, smtpContextMessage()); !errors.Is(err, context.Canceled) {
				t.Fatalf("expected pre-canceled send, got %v", err)
			}
		})
	}
}
