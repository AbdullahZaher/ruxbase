package core_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"syscall"
	"testing"

	"ganigeorgiev.com/pocketbase/dbx"
	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/jackc/pgx/v5/pgconn"
)

func TestIsDBUnavailableError(t *testing.T) {
	broken := &net.OpError{Op: "read", Err: syscall.ECONNRESET}

	for _, s := range []struct {
		name     string
		err      error
		expected bool
	}{
		{"nil", nil, false},
		{"plain", errors.New("boom"), false},
		{"missing row", sql.ErrNoRows, false},
		{"unique violation", &pgconn.PgError{Code: "23505"}, false},
		{"serialization", &pgconn.PgError{Code: "40001"}, false},
		{"too many connections", &pgconn.PgError{Code: "53300"}, true},
		{"statement timeout", &pgconn.PgError{Code: "57014"}, true},
		{"admin shutdown", &pgconn.PgError{Code: "57P01"}, true},
		{"pool or query timeout", fmt.Errorf("query: %w", context.DeadlineExceeded), true},
		{"broken connection", broken, true},
		{"with rollback error", dbx.Errors{broken, errors.New("rollback")}, true},
		{"client canceled", context.Canceled, false},
		{"hook HTTP request", &url.Error{Op: "Get", URL: "http://x", Err: broken}, false},
		{"file system", &os.PathError{Op: "open", Path: "x", Err: syscall.ENOSPC}, false},
	} {
		if result := core.IsDBUnavailableError(s.err); result != s.expected {
			t.Errorf("%s: expected %v, got %v", s.name, s.expected, result)
		}
	}
}
