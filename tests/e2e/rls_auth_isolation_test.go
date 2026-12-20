package e2e

import (
	"errors"
	"slices"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/AbdullahZaher/ruxbase/tests"
)

// rlsStatementDelay keeps a statement open long enough for a concurrent commit.
const rlsStatementDelay = 400 * time.Millisecond

// relatedIDsFor returns the visible rls_related ids of a fresh restricted transaction.
func relatedIDsFor(t *testing.T, f *rlsFixture, token string) []string {
	t.Helper()

	var ids []string
	err := tests.RunWithRLSRole(f.app, core.RLSAuthenticatedRole, token, func(txApp core.App) error {
		ids = visibleRelatedIDs(t, txApp)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	return ids
}

// Transaction-local claims must not survive on a pooled connection, and the
// identity of one transaction must not leak into the next one.
func TestRLSFunctionPolicyPoolReuseIsolation(t *testing.T) {
	f := newRLSFixture(t)
	want1 := expectedRelatedIDs(t, f, f.user1)

	for i := 0; i < 50; i++ {
		if got := relatedIDsFor(t, f, f.token1); !slices.Equal(got, want1) {
			t.Fatalf("round %d: verified user sees %v, want %v", i, got, want1)
		}
		if got := relatedIDsFor(t, f, f.token2); len(got) != 0 {
			t.Fatalf("round %d: unverified user sees %v", i, got)
		}
		if got := relatedIDsFor(t, f, ""); len(got) != 0 {
			t.Fatalf("round %d: request without a token sees %v", i, got)
		}
	}
}

// A rolled back savepoint restores the previous identity, and a prepared
// statement follows the identity of each execution.
func TestRLSFunctionPolicySavepointAndPreparedStatement(t *testing.T) {
	f := newRLSFixture(t)
	want1 := len(expectedRelatedIDs(t, f, f.user1))

	err := tests.RunWithRLSRole(f.app, core.RLSAuthenticatedRole, f.token1, func(txApp core.App) error {
		exec := func(query string, params dbx.Params) {
			if _, err := txApp.DB().NewQuery(query).Bind(params).Execute(); err != nil {
				t.Fatal(err)
			}
		}
		count := func() int {
			var total int
			if err := txApp.DB().NewQuery("EXECUTE rls_prepared").Row(&total); err != nil {
				t.Fatal(err)
			}
			return total
		}

		exec("PREPARE rls_prepared AS SELECT count(*) FROM rls_related", nil)
		defer exec("DEALLOCATE rls_prepared", nil)

		// more executions than the custom plan threshold of PostgreSQL
		for i := 0; i < 8; i++ {
			if got := count(); got != want1 {
				t.Fatalf("execution %d: got %d, want %d", i, got, want1)
			}
		}

		exec("SAVEPOINT switch_identity", nil)
		exec("SELECT ruxbase_rls.set_claims({:token}, true)", dbx.Params{"token": f.token2})
		if got := count(); got != 0 {
			t.Fatalf("unverified identity got %d rows", got)
		}
		exec("ROLLBACK TO SAVEPOINT switch_identity", nil)
		if got := count(); got != want1 {
			t.Fatalf("after the rollback got %d, want %d", got, want1)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// A statement keeps its snapshot while a concurrent transaction removes the
// membership (verified flag) or revokes the token; the next statement denies.
func TestRLSFunctionPolicyConcurrentRevocation(t *testing.T) {
	cases := []struct {
		name   string
		revoke func(t *testing.T, f *rlsFixture, user *core.Record)
	}{
		{"membership removed", func(t *testing.T, f *rlsFixture, user *core.Record) {
			user.SetVerified(false)
		}},
		{"token key rotated", func(t *testing.T, f *rlsFixture, user *core.Record) {
			user.RefreshTokenKey()
		}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newRLSFixture(t)
			addRelatedRecords(t, f, f.user1, 20)
			want := len(expectedRelatedIDs(t, f, f.user1))

			user, err := f.app.FindRecordById("users", f.user1.Id)
			if err != nil {
				t.Fatal(err)
			}

			committed := make(chan error, 1)
			err = tests.RunWithRLSRole(f.app, core.RLSAuthenticatedRole, f.token1, func(txApp core.App) error {
				go func() {
					time.Sleep(rlsStatementDelay)
					tc.revoke(t, f, user)
					committed <- f.app.Save(user)
				}()

				var during int
				err := txApp.DB().NewQuery("SELECT count(*) FROM rls_related WHERE pg_sleep(0.05) IS NOT NULL").Row(&during)
				if err != nil {
					return err
				}
				select {
				case err := <-committed:
					if err != nil {
						return err
					}
				default:
					return errors.New("the revocation did not commit during the statement")
				}
				if during != want {
					t.Fatalf("statement started before the revocation: got %d, want %d", during, want)
				}

				var after int
				if err := txApp.DB().NewQuery("SELECT count(*) FROM rls_related").Row(&after); err != nil {
					return err
				}
				if after != 0 {
					t.Fatalf("statement started after the revocation still sees %d rows", after)
				}
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
		})
	}
}
