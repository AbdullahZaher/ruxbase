package core

import (
	"context"
	"errors"
	"fmt"
	"os"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
)

func TestGetDefaultRetryInterval(t *testing.T) {
	t.Parallel()

	if i := getDefaultRetryInterval(-1); i.Milliseconds() != 1000 {
		t.Fatalf("Expected 1000ms, got %v", i)
	}

	if i := getDefaultRetryInterval(999); i.Milliseconds() != 1000 {
		t.Fatalf("Expected 1000ms, got %v", i)
	}

	if i := getDefaultRetryInterval(3); i.Milliseconds() != 200 {
		t.Fatalf("Expected 500ms, got %v", i)
	}
}

func TestBaseLockRetry(t *testing.T) {
	t.Parallel()

	scenarios := []struct {
		err              error
		failUntilAttempt int
		expectedAttempts int
	}{
		{nil, 3, 1},
		{errors.New("test"), 3, 1},
		{errors.New("database is locked"), 3, 1},
		{&pgconn.PgError{Code: "23505"}, 3, 1},
		{&pgconn.PgError{Code: "40001"}, 3, 3},
		{&pgconn.PgError{Code: "40P01"}, 3, 3},
		{fmt.Errorf("wrapped: %w", &pgconn.PgError{Code: "55P03"}), 3, 3},
		{errors.New("ERROR: could not serialize access (SQLSTATE 40001)"), 3, 3},
		{&pgconn.PgError{Code: "0A000", Message: "cached plan must not change result type"}, 3, 3},
		{&pgconn.PgError{Code: "0A000", Message: "unsupported feature"}, 3, 1},
	}

	for i, s := range scenarios {
		t.Run(fmt.Sprintf("%d_%#v", i, s.err), func(t *testing.T) {
			lastAttempt := 0

			err := baseLockRetry(func(attempt int) error {
				lastAttempt = attempt

				if attempt < s.failUntilAttempt {
					return s.err
				}

				return nil
			}, s.failUntilAttempt+2)

			if lastAttempt != s.expectedAttempts {
				t.Errorf("Expected lastAttempt to be %d, got %d", s.expectedAttempts, lastAttempt)
			}

			if s.failUntilAttempt == s.expectedAttempts && err != nil {
				t.Fatalf("Expected nil, got err %v", err)
			}

			if s.failUntilAttempt != s.expectedAttempts && s.err != nil && err == nil {
				t.Fatalf("Expected error %q, got nil", s.err)
			}
		})
	}
}

func TestBaseLockRetryInFailedTransaction(t *testing.T) {
	t.Parallel()

	original := &pgconn.PgError{Code: "40P01", Message: "deadlock detected"}

	var attempts int
	err := baseLockRetry(func(attempt int) error {
		attempts = attempt
		if attempt == 1 {
			return original
		}
		return &pgconn.PgError{Code: "25P02", Message: "current transaction is aborted"}
	}, 5)

	if attempts != 2 {
		t.Fatalf("Expected 2 attempts, got %d", attempts)
	}

	if err != original {
		t.Fatalf("Expected the original error, got %v", err)
	}
}

func TestSQLState(t *testing.T) {
	t.Parallel()

	scenarios := []struct {
		err      error
		expected string
	}{
		{nil, ""},
		{errors.New("test"), ""},
		{&pgconn.PgError{Code: "23505"}, "23505"},
		{fmt.Errorf("a: %w", &pgconn.PgError{Code: "40P01"}), "40P01"},
		{errors.New("ERROR: x (SQLSTATE 22007); failed query: SELECT 1"), "22007"},
	}

	for i, s := range scenarios {
		if v := sqlState(s.err); v != s.expected {
			t.Errorf("[%d] Expected %q, got %q", i, s.expected, v)
		}
	}
}

func TestBaseLockRetryCachedPlanTxVsNonTx(t *testing.T) {
	t.Parallel()

	cachedPlanErr := &pgconn.PgError{Code: "0A000", Message: "cached plan must not change result type"}

	// Non-transactional: 0A000 is retried and recovers when the next attempt succeeds.
	var nonTxAttempts int
	err := baseLockRetry(func(attempt int) error {
		nonTxAttempts = attempt
		if attempt == 1 {
			return cachedPlanErr
		}
		return nil
	}, 3)
	if err != nil {
		t.Fatalf("expected non-tx 0A000 to recover, got %v", err)
	}
	if nonTxAttempts != 2 {
		t.Fatalf("expected 2 non-tx attempts, got %d", nonTxAttempts)
	}

	// Transactional: 0A000 aborts the tx, next attempt returns 25P02, and baseLockRetry
	// returns the original 0A000 immediately without duplicating further attempts.
	var txAttempts int
	err = baseLockRetry(func(attempt int) error {
		txAttempts = attempt
		if attempt == 1 {
			return cachedPlanErr
		}
		return &pgconn.PgError{Code: "25P02", Message: "current transaction is aborted"}
	}, 5)
	if !errors.Is(err, cachedPlanErr) {
		t.Fatalf("expected original 0A000 error, got %v", err)
	}
	if txAttempts != 2 {
		t.Fatalf("expected exactly 2 tx attempts (fail + 25P02 abort check), got %d", txAttempts)
	}
}

func TestModelQueryDefaultTimeout(t *testing.T) {
	t.Parallel()

	const testDataDir = "./pb_base_app_test_data_dir/"
	defer os.RemoveAll(testDataDir)

	app := NewBaseApp(BaseAppConfig{
		DataDir: testDataDir,
	})
	defer app.ClearBootstrap()

	if err := app.Bootstrap(); err != nil {
		t.Fatal(err)
	}

	demo1, err := app.FindCollectionByNameOrId(CollectionNameSuperusers)
	if err != nil {
		t.Fatal(err)
	}

	t.Run("non-expired config timeout with default app context", func(t *testing.T) {
		var records []*Record
		err = app.RecordQuery(demo1).All(&records)
		if err != nil {
			t.Fatal("Expected the query to succeed")
		}
	})

	t.Run("non-expired config timeout with invalid custom app context", func(t *testing.T) {
		cancelledCtx, cancel := context.WithCancel(context.Background())
		cancel()

		var records []*Record
		err = app.WithContext(cancelledCtx).RecordQuery(demo1).All(&records)
		if err == nil {
			t.Fatal("Expected the query to fail")
		}
	})

	t.Run("expired config timeout with default app context", func(t *testing.T) {
		oldQueryTimeout := app.config.QueryTimeout
		app.config.QueryTimeout = 0
		defer func() { app.config.QueryTimeout = oldQueryTimeout }()

		var records []*Record
		err = app.RecordQuery(demo1).All(&records)
		if err == nil {
			t.Fatal("Expected the query to fail")
		}
	})

	t.Run("expired config timeout with valid custom app context", func(t *testing.T) {
		oldQueryTimeout := app.config.QueryTimeout
		app.config.QueryTimeout = 0
		defer func() { app.config.QueryTimeout = oldQueryTimeout }()

		var records []*Record
		err = app.WithContext(context.Background()).RecordQuery(demo1).All(&records)
		if err != nil {
			t.Fatal("Expected the query to succeed")
		}
	})
}
