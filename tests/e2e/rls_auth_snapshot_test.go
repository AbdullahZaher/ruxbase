package e2e

import (
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/AbdullahZaher/ruxbase/tests"
)

const (
	// rlsTokenVerificationsPerStatement bounds the auth collection lookups (the
	// RLS token verifications of ruxbase_rls.auth()) of one statement. The measured
	// value is 2 at both 2 and 202 rows, so the bound does not depend on the rows.
	rlsTokenVerificationsPerStatement = 2

	// rlsExtraRelatedRecords adds rows so that a per-row verification stands out.
	rlsExtraRelatedRecords = 200

	// rlsShortTokenDuration is shorter than the statement of the expiry test.
	rlsShortTokenDuration = 2 * time.Second

	// rlsRowDelaySeconds makes the visible rows of the expiry test outlive the token.
	rlsRowDelaySeconds = "0.05"
)

// authCollectionLookups returns the scans of the auth collection (the lookup of
// the token verification) in the current transaction.
func authCollectionLookups(t *testing.T, txApp core.App) int {
	t.Helper()

	var lookups int
	err := txApp.DB().NewQuery(`
		SELECT coalesce(sum(seq_scan + idx_scan), 0)::int
		FROM pg_stat_xact_user_tables
		WHERE relname = '_collections'`).Row(&lookups)
	if err != nil {
		t.Fatal(err)
	}

	return lookups
}

// addRelatedRecords adds records of the rls_related fixture owned by the owner.
func addRelatedRecords(t *testing.T, f *rlsFixture, owner *core.Record, n int) {
	t.Helper()

	for i := 0; i < n; i++ {
		rec := core.NewRecord(f.related)
		rec.Set("owner", owner.Id)
		rec.Set("title", fmt.Sprintf("extra%d", i))
		if err := f.app.Save(rec); err != nil {
			t.Fatal(err)
		}
	}
}

// visibleRelatedIDs returns the ids of the rls_related records visible to the
// role of the transaction.
func visibleRelatedIDs(t *testing.T, txApp core.App) []string {
	t.Helper()

	var ids []string
	if err := txApp.DB().NewQuery("SELECT id FROM rls_related ORDER BY id").Column(&ids); err != nil {
		t.Fatal(err)
	}

	return ids
}

// execRowsAffected runs the statement and returns the number of the affected rows.
func execRowsAffected(t *testing.T, txApp core.App, query string) int64 {
	t.Helper()

	res, err := txApp.DB().NewQuery(query).Execute()
	if err != nil {
		t.Fatal(err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		t.Fatal(err)
	}

	return n
}

// expectedOwnedIDs is an independent oracle of the rules "owner = @request.auth.id
// && owner.verified = true". It filters the stored records in Go, without the RLS
// policies. A nil owner (no or rejected token) gets nothing, and so does an
// unverified owner.
func expectedOwnedIDs(t *testing.T, f *rlsFixture, collection string, owner *core.Record) []string {
	t.Helper()

	if owner == nil {
		return nil
	}

	user, err := f.app.FindRecordById("users", owner.Id)
	if err != nil {
		t.Fatal(err)
	}
	if !user.GetBool("verified") {
		return nil
	}

	records, err := f.app.FindAllRecords(collection, dbx.HashExp{"owner": owner.Id})
	if err != nil {
		t.Fatal(err)
	}

	ids := make([]string, 0, len(records))
	for _, r := range records {
		ids = append(ids, r.Id)
	}
	sort.Strings(ids)

	return ids
}

// expectedRelatedIDs is the oracle of the rls_related list rule.
func expectedRelatedIDs(t *testing.T, f *rlsFixture, owner *core.Record) []string {
	t.Helper()

	return expectedOwnedIDs(t, f, "rls_related", owner)
}

// The function policy of rls_related verifies the token once per statement, not
// once per row (each verification looks up the auth collection).
func TestRLSFunctionPolicyVerifiesTokenOncePerStatement(t *testing.T) {
	f := newRLSFixture(t)
	addRelatedRecords(t, f, f.user1, rlsExtraRelatedRecords)

	err := tests.RunWithRLSRole(f.app, core.RLSAuthenticatedRole, f.token1, func(txApp core.App) error {
		before := authCollectionLookups(t, txApp)
		total := countRows(t, txApp, "rls_related")
		lookups := authCollectionLookups(t, txApp) - before

		if want := len(expectedRelatedIDs(t, f, f.user1)); total != want {
			t.Fatalf("Expected %d visible records, got %d", want, total)
		}
		if lookups > rlsTokenVerificationsPerStatement {
			t.Fatalf("Expected at most %d token verifications for %d rows, got %d",
				rlsTokenVerificationsPerStatement, total, lookups)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// A token change inside the statement must take effect for the rows after the
// change: the first visible row switches the identity to the unverified user, so
// the second visible row must be denied.
func TestRLSFunctionPolicyFollowsTokenChangeMidStatement(t *testing.T) {
	f := newRLSFixture(t)

	err := tests.RunWithRLSRole(f.app, core.RLSAuthenticatedRole, f.token1, func(txApp core.App) error {
		var total int
		err := txApp.DB().NewQuery(
			"SELECT count(*) FROM rls_related WHERE " + core.RLSSchema + ".set_claims({:token}, true) IS NOT NULL",
		).Bind(dbx.Params{"token": f.token2}).Row(&total)
		if err != nil {
			t.Fatal(err)
		}

		if total != 1 {
			t.Fatalf("Expected only the row before the token change to be visible, got %d", total)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// A token that expires inside the statement must stop the visibility of the
// remaining rows.
func TestRLSFunctionPolicyRechecksExpiryMidStatement(t *testing.T) {
	f := newRLSFixture(t)
	addRelatedRecords(t, f, f.user1, rlsExtraRelatedRecords/2)

	shortToken, err := f.user1.NewRLSToken(rlsShortTokenDuration)
	if err != nil {
		t.Fatal(err)
	}

	visible := len(expectedRelatedIDs(t, f, f.user1))
	err = tests.RunWithRLSRole(f.app, core.RLSAuthenticatedRole, shortToken, func(txApp core.App) error {
		var total int
		query := fmt.Sprintf("SELECT count(*) FROM rls_related WHERE pg_sleep(%s) IS NOT NULL", rlsRowDelaySeconds)
		if err := txApp.DB().NewQuery(query).Row(&total); err != nil {
			t.Fatal(err)
		}

		if total <= 0 || total >= visible {
			t.Fatalf("Expected the token to expire inside the statement (0 < rows < %d), got %d", visible, total)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// The visible records of every role, token and token state must match the oracle.
func TestRLSFunctionPolicyEquivalence(t *testing.T) {
	f := newRLSFixture(t)
	addRelatedRecords(t, f, f.user1, rlsExtraRelatedRecords)

	// a zero or negative duration falls back to the default lifetime, so the
	// expired token is issued with a short lifetime and used after it
	expired, err := f.user1.NewRLSToken(rlsShortTokenDuration)
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(rlsShortTokenDuration + time.Second)

	tampered := f.token1[:len(f.token1)-2] + "xx"
	if tampered == f.token1 {
		tampered = f.token1[:len(f.token1)-2] + "yy"
	}

	cases := []struct {
		name     string
		role     string
		token    string
		owner    *core.Record
		rejected bool
	}{
		{"authenticated verified user", core.RLSAuthenticatedRole, f.token1, f.user1, false},
		{"anonymous role with a verified user's token", core.RLSAnonRole, f.token1, f.user1, false},
		{"unverified user", core.RLSAuthenticatedRole, f.token2, f.user2, false},
		{"no token", core.RLSAnonRole, "", nil, false},
		{"expired token", core.RLSAuthenticatedRole, expired, nil, true},
		{"tampered signature", core.RLSAuthenticatedRole, tampered, nil, true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var got []string
			err := tests.RunWithRLSRole(f.app, tc.role, tc.token, func(txApp core.App) error {
				got = visibleRelatedIDs(t, txApp)
				return nil
			})

			if tc.rejected {
				if err == nil || !strings.Contains(err.Error(), "invalid or expired") {
					t.Fatalf("Expected the token to be rejected, got %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}

			if want := expectedRelatedIDs(t, f, tc.owner); !slices.Equal(got, want) {
				t.Fatalf("Expected the records %v, got %v", want, got)
			}
		})
	}
}

// TestRLSFunctionPolicyWriteRulesEquivalence checks the update and delete function
// policies (their rules need the verified owner join) against the oracle. Each case
// rolls back, so the cases don't change the records of each other.
func TestRLSFunctionPolicyWriteRulesEquivalence(t *testing.T) {
	f := newRLSFixture(t)
	rule := "owner = @request.auth.id && owner.verified = true"

	writes := core.NewBaseCollection("rls_writes")
	writes.Fields.Add(
		&core.RelationField{Name: "owner", CollectionId: f.user1.Collection().Id, MaxSelect: 1},
		&core.TextField{Name: "title"},
	)
	writes.ListRule = &rule
	writes.UpdateRule = &rule
	writes.DeleteRule = &rule
	if err := f.app.Save(writes); err != nil {
		t.Fatal(err)
	}

	for _, owner := range []*core.Record{f.user1, f.user2} {
		for i := 0; i < 3; i++ {
			rec := core.NewRecord(writes)
			rec.Set("owner", owner.Id)
			rec.Set("title", "seed")
			if err := f.app.Save(rec); err != nil {
				t.Fatal(err)
			}
		}
	}

	errRollback := errors.New("rollback")
	cases := []struct {
		name  string
		token string
		owner *core.Record
	}{
		{"verified owner", f.token1, f.user1},
		{"unverified owner", f.token2, f.user2},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			want := int64(len(expectedOwnedIDs(t, f, "rls_writes", tc.owner)))
			err := tests.RunWithRLSRole(f.app, core.RLSAuthenticatedRole, tc.token, func(txApp core.App) error {
				updated := execRowsAffected(t, txApp, "UPDATE rls_writes SET title = 'updated'")
				deleted := execRowsAffected(t, txApp, "DELETE FROM rls_writes")
				if updated != want || deleted != want {
					t.Fatalf("Expected %d updated and %d deleted records, got %d and %d", want, want, updated, deleted)
				}
				return errRollback
			})
			if !errors.Is(err, errRollback) {
				t.Fatalf("Expected the transaction to roll back, got %v", err)
			}
		})
	}
}
