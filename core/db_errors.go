package core

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"io"
	"net"
	"net/url"
	"slices"
	"strings"
	"syscall"

	"ganigeorgiev.com/pocketbase/dbx"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// ruxbase: classification of the database failures that are not caused by the request

// ErrAuthLookupFailed marks the errors of a token or key lookup that could
// not be completed. It doesn't mean that the credential is invalid.
var ErrAuthLookupFailed = errors.New("failed to look up the authentication record")

// IsDBUnavailableError reports whether err is a database connection, pool or
// timeout failure, after which the same request may succeed later.
func IsDBUnavailableError(err error) bool {
	// dbx returns the statement and rollback errors in a slice without Unwrap
	var errs dbx.Errors
	if errors.As(err, &errs) {
		return slices.ContainsFunc(errs, IsDBUnavailableError)
	}

	var connectErr *pgconn.ConnectError
	if errors.As(err, &connectErr) {
		return true
	}

	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		switch pgErr.Code {
		case "55P03", "25P03", "25P04": // lock and transaction timeouts
			return true
		}
		// connection, insufficient resources, operator intervention and system errors
		return hasSQLStateClass(pgErr.Code, "08", "53", "57", "58")
	}

	return errors.Is(err, driver.ErrBadConn) ||
		errors.Is(err, sql.ErrConnDone) ||
		errors.Is(err, pgconn.ErrConnClosed) ||
		isNetworkError(err)
}

// isOutcomeUnknownError reports whether the statement or commit that failed
// with err may still have been applied by the database.
func isOutcomeUnknownError(err error) bool {
	// pgx marks "conn closed" as safe to retry also after a reply was lost
	if errors.Is(err, pgconn.ErrConnClosed) {
		return true
	}

	var connectErr *pgconn.ConnectError
	if errors.As(err, &connectErr) || errors.Is(err, driver.ErrBadConn) || pgconn.SafeToRetry(err) {
		return false // nothing was sent
	}

	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		// the server rejected the statement unless the connection or the backend is going away
		switch pgErr.Code {
		case "40003", "57P01", "57P02":
			return true
		}
		return hasSQLStateClass(pgErr.Code, "08")
	}

	return errors.Is(err, context.Canceled) || isNetworkError(err)
}

// isNetworkError reports whether err is a broken or timed out connection.
func isNetworkError(err error) bool {
	// the errors of the HTTP requests (eg. from hooks) are not database errors
	var urlErr *url.Error
	if errors.As(err, &urlErr) {
		return false
	}

	var opErr *net.OpError

	return errors.As(err, &opErr) ||
		pgconn.Timeout(err) ||
		errors.Is(err, context.DeadlineExceeded) ||
		errors.Is(err, io.ErrUnexpectedEOF) ||
		errors.Is(err, net.ErrClosed) ||
		errors.Is(err, syscall.ECONNRESET) ||
		errors.Is(err, syscall.ECONNREFUSED) ||
		errors.Is(err, syscall.EPIPE)
}

// isInvalidValueError reports whether the database rejected a query argument.
func isInvalidValueError(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && hasSQLStateClass(pgErr.Code, "22")
}

func hasSQLStateClass(code string, classes ...string) bool {
	for _, class := range classes {
		if strings.HasPrefix(code, class) {
			return true
		}
	}
	return false
}

// authLookupError marks a lookup failure that is neither a missing record nor
// an invalid value (see [ErrAuthLookupFailed]).
func authLookupError(err error) error {
	if err == nil || errors.Is(err, sql.ErrNoRows) || isInvalidValueError(err) {
		return err
	}
	return errors.Join(ErrAuthLookupFailed, err)
}

// commitError marks the errors of a failed transaction commit.
type commitError struct{ err error }

func (e *commitError) Error() string { return e.err.Error() }

func (e *commitError) Unwrap() error { return e.err }

// isUnknownCommitError reports whether err is a commit failure after which
// the transaction may still be applied.
func isUnknownCommitError(err error) bool {
	var commitErr *commitError
	if !errors.As(err, &commitErr) || errors.Is(err, pgx.ErrTxCommitRollback) {
		return false
	}

	// only an answer of the server proves a failure: after a lost connection
	// the driver can report that nothing was sent although the commit was
	var pgErr *pgconn.PgError

	return !errors.As(commitErr.err, &pgErr) || isOutcomeUnknownError(pgErr)
}
