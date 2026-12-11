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

func TestBackgroundScopeAwaitDoesNotCloseAdmission(t *testing.T) {
	app := NewBaseApp(BaseAppConfig{DatabaseURL: "postgres://dummy:dummy@127.0.0.1:5432/dummy"})
	release := make(chan struct{})
	if !app.RunBackgroundTask(func(context.Context) { <-release }) {
		t.Fatal("initial admission failed")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err := app.AwaitBackgroundTasks(ctx)
	close(release)
	if err == nil {
		t.Fatal("canceled wait falsely succeeded")
	}
	ctx, cancel = context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := app.AwaitBackgroundTasks(ctx); err != nil {
		t.Fatal(err)
	}
	if !app.RunBackgroundTask(func(context.Context) {}) {
		t.Fatal("await unexpectedly closed admission")
	}
	if err := app.WaitBackgroundTasks(); err != nil {
		t.Fatal(err)
	}
}

func TestBackgroundScopeRejectsOverCapacity(t *testing.T) {
	scope := newBgTaskScope()
	release := make(chan struct{})
	defer func() {
		close(release)
		if err := scope.drain(5*time.Second, time.Second); err != nil {
			t.Error(err)
		}
	}()
	for i := 0; i < maxBackgroundTasks; i++ {
		if !scope.admit(func(context.Context) { <-release }) {
			t.Fatalf("rejected task %d before reaching capacity", i)
		}
	}
	if scope.admit(func(context.Context) {}) {
		t.Fatal("accepted work above capacity")
	}
}
