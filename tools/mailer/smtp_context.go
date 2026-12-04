package mailer

import (
	"context"
	"crypto/tls"
	"net"
	"net/smtp"
	"time"
)

// sendSMTPContext uses the standard SMTP client with a socket owned by this
// operation. Closing the socket on cancellation interrupts greeting, TLS,
// authentication and DATA I/O without leaving a detached sender behind.
// MIME construction and application hooks are deliberately synchronous.
func (c *SMTPClient) sendSMTPContext(ctx context.Context, address string, auth smtp.Auth, from string, recipients []string, mime []byte) (err error) {
	dialer := net.Dialer{}
	conn, err := dialer.DialContext(ctx, "tcp", address)
	if err != nil {
		return err
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	defer func() {
		if err != nil && ctx.Err() != nil {
			err = ctx.Err()
		}
	}()

	if deadline, ok := ctx.Deadline(); ok {
		if err := conn.SetDeadline(deadline); err != nil {
			return err
		}
	}

	// Preserve implicit TLS and opportunistic STARTTLS behavior; never
	// disable certificate validation or bypass the existing smtp.Auth.
	tlsConfig := &tls.Config{ServerName: c.Host, MinVersion: tls.VersionTLS12}
	transport := conn
	if c.TLS {
		secure := tls.Client(conn, tlsConfig)
		if err := secure.HandshakeContext(ctx); err != nil {
			return err
		}
		transport = secure
	}
	client, err := smtp.NewClient(transport, c.Host)
	if err != nil {
		return err
	}
	defer client.Close()
	if c.LocalName != "" {
		if err := client.Hello(c.LocalName); err != nil {
			return err
		}
	}
	if !c.TLS {
		if supported, _ := client.Extension("STARTTLS"); supported {
			if err := client.StartTLS(tlsConfig); err != nil {
				return err
			}
		}
	}
	if auth != nil {
		if err := client.Auth(auth); err != nil {
			return err
		}
	}
	if err := client.Mail(from); err != nil {
		return err
	}
	for _, recipient := range recipients {
		if err := client.Rcpt(recipient); err != nil {
			return err
		}
	}
	writer, err := client.Data()
	if err != nil {
		return err
	}
	if _, err := writer.Write(mime); err != nil {
		return err
	}
	if err := writer.Close(); err != nil {
		return err
	}
	// DATA acceptance is the delivery boundary. QUIT is best effort; do not
	// turn a successfully accepted message into a failed send.
	// DATA was accepted; bound the best-effort QUIT exchange separately.
	quitDeadline := time.Now().Add(time.Second)
	if deadline, ok := ctx.Deadline(); ok && deadline.Before(quitDeadline) {
		quitDeadline = deadline
	}
	if conn.SetDeadline(quitDeadline) == nil {
		_ = client.Quit()
	}
	return nil
}
