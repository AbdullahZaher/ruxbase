package mailer

import (
	"context"
	"errors"
	"io"
)

// Bound raw input before MIME encoding, which adds overhead.
const smtpMaxBufferedInput = 8 << 20
const smtpMaxBufferedParts = 256

var errSMTPInputLimit = errors.New("cancellable SMTP message exceeds buffered input limit")

type smtpInputBudget struct {
	remaining int64
	exceeded  bool
}

func newSMTPInputBudget(m *Message) (*smtpInputBudget, error) {
	if len(m.To)+len(m.Cc)+len(m.Bcc)+len(m.Headers)+len(m.Attachments)+len(m.InlineAttachments) > smtpMaxBufferedParts {
		return nil, errSMTPInputLimit
	}
	budget := &smtpInputBudget{remaining: smtpMaxBufferedInput}
	consume := func(values ...string) bool {
		for _, value := range values {
			budget.remaining -= int64(len(value))
			if budget.remaining < 0 {
				return false
			}
		}
		return true
	}
	if !consume(m.From.Name, m.From.Address, m.Subject, m.HTML, m.Text) {
		return nil, errSMTPInputLimit
	}
	for _, addresses := range [][]string{
		addressesToStrings(m.To, true),
		addressesToStrings(m.Cc, true),
		addressesToStrings(m.Bcc, true),
	} {
		if !consume(addresses...) {
			return nil, errSMTPInputLimit
		}
	}
	for k, v := range m.Headers {
		if !consume(k, v) {
			return nil, errSMTPInputLimit
		}
	}
	for name := range m.Attachments {
		if !consume(name) {
			return nil, errSMTPInputLimit
		}
	}
	for name := range m.InlineAttachments {
		if !consume(name) {
			return nil, errSMTPInputLimit
		}
	}
	return budget, nil
}

type smtpBudgetReader struct {
	ctx context.Context
	src io.Reader
	b   *smtpInputBudget
}

func (b *smtpInputBudget) reader(ctx context.Context, src io.Reader) io.Reader {
	return &smtpBudgetReader{ctx: ctx, src: src, b: b}
}

func (r *smtpBudgetReader) Read(p []byte) (int, error) {
	if r.b.exceeded {
		return 0, errSMTPInputLimit
	}
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	if len(p) == 0 {
		return 0, nil
	}
	// One extra byte distinguishes exact-size EOF from overflow.
	if int64(len(p)) > r.b.remaining {
		p = p[:r.b.remaining+1]
	}
	n, err := r.src.Read(p)
	if int64(n) > r.b.remaining {
		r.b.exceeded = true
		return 0, errSMTPInputLimit
	}
	r.b.remaining -= int64(n)
	return n, err
}
