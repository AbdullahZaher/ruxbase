package mailer

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func TestSendmailContextTerminatesProcess(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("sendmail is a Unix transport")
	}
	dir := t.TempDir()
	ready := filepath.Join(dir, "ready")
	t.Setenv("RUXBASE_SENDMAIL_TEST_READY", ready)
	command := filepath.Join(dir, "sendmail")
	if err := os.WriteFile(command, []byte("#!/bin/sh\nprintf ready > \"$RUXBASE_SENDMAIL_TEST_READY\"\nexec sleep 60\n"), 0700); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	result := make(chan error, 1)
	go func() { result <- runSendmail(ctx, command, bytes.NewBufferString("test mail")) }()
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		if _, err := os.Stat(ready); err == nil {
			break
		}
		select {
		case err := <-result:
			t.Fatalf("sendmail exited before cancellation: %v", err)
		case <-ctx.Done():
			t.Fatal("sendmail fixture never started")
		case <-ticker.C:
		}
	}
	cancel()
	select {
	case err := <-result:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context cancellation, got %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("sendmail process did not terminate")
	}
}
