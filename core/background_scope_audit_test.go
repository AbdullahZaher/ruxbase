package core

import (
	"context"
	"testing"
	"time"
)

func TestBackgroundScopeDrainTimeoutKeepsAdmissionClosed(t *testing.T) {
	scope := newBgTaskScope()
	started := make(chan struct{})
	release := make(chan struct{})
	finished := make(chan struct{})
	if !scope.admit(func(context.Context) {
		close(started)
		<-release
		close(finished)
	}) {
		t.Fatal("initial admission failed")
	}
	<-started
	t.Cleanup(func() {
		select {
		case <-release:
		default:
			close(release)
		}
		<-finished
	})
	if err := scope.drain(time.Millisecond, time.Millisecond); err == nil {
		t.Fatal("drain falsely succeeded with a non-cooperative task")
	}
	if scope.admit(func(context.Context) {}) {
		t.Fatal("admission reopened after a failed drain")
	}
	if err := scope.reopen(); err == nil {
		t.Fatal("scope reopened while old task was active")
	}
	close(release)
	if err := scope.drain(time.Second, time.Second); err != nil {
		t.Fatal(err)
	}
	if err := scope.reopen(); err != nil {
		t.Fatal(err)
	}
	if !scope.admit(func(context.Context) {}) {
		t.Fatal("admission failed after successful drain")
	}
	if err := scope.drain(time.Second, time.Second); err != nil {
		t.Fatal(err)
	}
}
