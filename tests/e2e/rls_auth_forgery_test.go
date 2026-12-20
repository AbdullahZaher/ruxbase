package e2e

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/AbdullahZaher/ruxbase/tests"
)

// rlsJoinRule needs a join, so it compiles to a policy function.
const rlsJoinRule = "owner = @request.auth.id && owner.verified = true"

// useJoinRuleForAllOperations gives rls_related a policy function per operation
// and returns the id of a record of user1.
func useJoinRuleForAllOperations(t *testing.T, f *rlsFixture) string {
	t.Helper()

	rule := rlsJoinRule
	f.related.ListRule = &rule
	f.related.ViewRule = &rule
	f.related.CreateRule = &rule
	f.related.UpdateRule = &rule
	f.related.DeleteRule = &rule
	if err := f.app.Save(f.related); err != nil {
		t.Fatal(err)
	}

	var id string
	err := f.app.DB().NewQuery("SELECT id FROM rls_related WHERE owner = {:o} LIMIT 1").
		Bind(dbx.Params{"o": f.user1.Id}).Row(&id)
	if err != nil {
		t.Fatal(err)
	}

	return id
}

// policyCalls returns a direct call of every policy function of rls_related with
// {:snapshot} as the caller supplied auth argument.
func policyCalls(t *testing.T, f *rlsFixture, recordID string) map[string]string {
	t.Helper()

	var names []string
	err := f.app.DB().NewQuery(`
		SELECT p.proname FROM pg_proc p JOIN pg_namespace n ON n.oid = p.pronamespace
		WHERE n.nspname = 'ruxbase_rls' AND starts_with(p.proname, 'rls_' || {:id} || '_')
	`).Bind(dbx.Params{"id": f.related.Id}).Column(&names)
	if err != nil {
		t.Fatal(err)
	}
	if len(names) != 5 {
		t.Fatalf("Expected a policy function per operation, got %v", names)
	}

	row, err := json.Marshal(map[string]any{"id": "forged000000001", "owner": f.user1.Id, "title": "x"})
	if err != nil {
		t.Fatal(err)
	}

	calls := map[string]string{}
	for _, name := range names {
		arg := "'" + recordID + "'"
		if strings.HasSuffix(name, "_create") {
			arg = "'" + string(row) + "'::jsonb"
		}
		calls[name] = fmt.Sprintf(`SELECT ruxbase_rls."%s"(%s, {:snapshot}::jsonb)`, name, arg)
	}

	return calls
}

func callPolicy(t *testing.T, txApp core.App, query, snapshot string) bool {
	t.Helper()

	var matched bool
	if err := txApp.DB().NewQuery(query).Bind(dbx.Params{"snapshot": snapshot}).Row(&matched); err != nil {
		t.Fatal(err)
	}

	return matched
}

// A restricted role can execute the policy functions directly, so no argument of
// theirs may supply the identity.
func TestRLSPolicyFunctionsRejectForgedAuthArgument(t *testing.T) {
	f := newRLSFixture(t)
	calls := policyCalls(t, f, useJoinRuleForAllOperations(t, f))

	identity := map[string]string{
		"id":             f.user1.Id,
		"collectionId":   f.user1.Collection().Id,
		"collectionName": f.user1.Collection().Name,
	}
	forgeries := map[string]map[string]any{
		"unsigned":   {"token": "", "auth": identity, "exp": 9999999999},
		"bad mac":    {"token": "", "auth": identity, "exp": 9999999999, "mac": strings.Repeat("0", 64)},
		"null token": {"token": nil, "auth": identity, "exp": 9999999999, "mac": ""},
		"bad exp":    {"token": "", "auth": identity, "exp": "never"},
	}

	for _, role := range []string{core.RLSAnonRole, core.RLSAuthenticatedRole} {
		err := tests.RunWithRLSRole(f.app, role, "", func(txApp core.App) error {
			if _, err := txApp.DB().NewQuery("SELECT set_config('ruxbase.token', '', true)").Execute(); err != nil {
				return err
			}
			for label, forged := range forgeries {
				raw, err := json.Marshal(forged)
				if err != nil {
					return err
				}
				for name, query := range calls {
					if callPolicy(t, txApp, query, string(raw)) {
						t.Errorf("%s: %s accepted the %q forgery", role, name, label)
					}
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
}

// A genuine snapshot kept by the caller must not outlive a token revocation, and
// it must not be editable into another identity.
func TestRLSPolicyFunctionsRejectReplayedOrEditedSnapshot(t *testing.T) {
	f := newRLSFixture(t)
	calls := policyCalls(t, f, useJoinRuleForAllOperations(t, f))

	user, err := f.app.FindRecordById("users", f.user1.Id)
	if err != nil {
		t.Fatal(err)
	}

	err = tests.RunWithRLSRole(f.app, core.RLSAuthenticatedRole, f.token2, func(txApp core.App) error {
		var own string
		if err := txApp.DB().NewQuery("SELECT ruxbase_rls.auth_snapshot()::text").Row(&own); err != nil {
			return err
		}
		edited := strings.ReplaceAll(own, f.user2.Id, f.user1.Id)
		for name, query := range calls {
			if callPolicy(t, txApp, query, edited) {
				t.Errorf("%s accepted an edited snapshot", name)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	err = tests.RunWithRLSRole(f.app, core.RLSAuthenticatedRole, f.token1, func(txApp core.App) error {
		var kept string
		if err := txApp.DB().NewQuery("SELECT ruxbase_rls.auth_snapshot()::text").Row(&kept); err != nil {
			return err
		}

		user.RefreshTokenKey()
		if err := f.app.Save(user); err != nil {
			return err
		}

		for name, query := range calls {
			if callPolicy(t, txApp, query, kept) {
				t.Errorf("%s accepted a snapshot taken before the token was revoked", name)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// The signing key and the helpers that use it are not reachable by the roles.
func TestRLSSnapshotSigningIsPrivate(t *testing.T) {
	f := newRLSFixture(t)

	for _, role := range []string{core.RLSAnonRole, core.RLSAuthenticatedRole} {
		for _, query := range []string{
			"SELECT count(*) FROM ruxbase_rls.snapshot_key",
			"SELECT ruxbase_rls.auth_checked('{}'::jsonb)",
		} {
			err := tests.RunWithRLSRole(f.app, role, "", func(txApp core.App) error {
				_, err := txApp.DB().NewQuery(query).Execute()
				return err
			})
			if err == nil || !strings.Contains(err.Error(), "permission denied") {
				t.Errorf("%s: expected %q to be denied, got %v", role, query, err)
			}
		}
	}
}

// The policies themselves (not only set_claims) must reject a bad token that the
// role stored directly in the setting.
func TestRLSFunctionPolicyRejectsBadTokenSetting(t *testing.T) {
	f := newRLSFixture(t)

	expired, err := f.user1.NewRLSToken(rlsShortTokenDuration)
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(rlsShortTokenDuration + time.Second)

	for name, token := range map[string]string{
		"expired":  expired,
		"tampered": f.token1[:len(f.token1)-4] + "AAAA",
		"garbage":  "a.b.c",
	} {
		err := tests.RunWithRLSRole(f.app, core.RLSAuthenticatedRole, "", func(txApp core.App) error {
			if _, err := txApp.DB().NewQuery("SELECT set_config('ruxbase.token', {:t}, true)").
				Bind(dbx.Params{"t": token}).Execute(); err != nil {
				return err
			}
			if got := visibleRelatedIDs(t, txApp); len(got) != 0 {
				t.Errorf("%s token: visible records %v", name, got)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
}

// The view and create function policies follow the rule like the other operations.
func TestRLSFunctionPolicyViewAndCreate(t *testing.T) {
	f := newRLSFixture(t)
	id := useJoinRuleForAllOperations(t, f)
	want := expectedRelatedIDs(t, f, f.user1)

	// the view rule policy applies only to the API role
	errRollback := errors.New("rollback")
	for _, tc := range []struct {
		name, token string
		want        int
	}{{"owner", f.token1, 1}, {"unverified user", f.token2, 0}, {"no token", "", 0}} {
		err := f.app.RunInTransaction(func(txApp core.App) error {
			if _, err := txApp.DB().NewQuery(`
				SELECT set_config('role', 'ruxbase_api', true),
					set_config('ruxbase.token', {:token}, true),
					set_config('ruxbase.rule', 'view', true)
			`).Bind(dbx.Params{"token": tc.token}).Execute(); err != nil {
				return err
			}
			var got int
			if err := txApp.DB().NewQuery("SELECT count(*) FROM rls_related WHERE id = {:id}").
				Bind(dbx.Params{"id": id}).Row(&got); err != nil {
				return err
			}
			if got != tc.want {
				t.Errorf("view as %s: got %d records, want %d", tc.name, got, tc.want)
			}
			return errRollback
		})
		if !errors.Is(err, errRollback) {
			t.Fatal(err)
		}
	}

	insert := "INSERT INTO rls_related (id, owner, title) VALUES ({:id}, {:owner}, 'new')"
	for _, tc := range []struct {
		name, token, id, owner string
		allowed                bool
	}{
		{"own record", f.token1, "rlsnew000000001", f.user1.Id, true},
		{"record of another user", f.token1, "rlsnew000000002", f.user2.Id, false},
		{"unverified user", f.token2, "rlsnew000000003", f.user2.Id, false},
	} {
		err := tests.RunWithRLSRole(f.app, core.RLSAuthenticatedRole, tc.token, func(txApp core.App) error {
			_, err := txApp.DB().NewQuery(insert).Bind(dbx.Params{"id": tc.id, "owner": tc.owner}).Execute()
			return err
		})
		if tc.allowed && err != nil {
			t.Errorf("%s: %v", tc.name, err)
		}
		if !tc.allowed && (err == nil || !strings.Contains(err.Error(), "row-level security")) {
			t.Errorf("%s: expected a policy violation, got %v", tc.name, err)
		}
	}

	if got := relatedIDsFor(t, f, f.token1); !slices.Equal(got, want) {
		t.Fatalf("Expected %v after the rolled back inserts, got %v", want, got)
	}
}

// Inside one client message the statement timestamp doesn't change, so a kept
// snapshot must be rejected because a revocation was committed in between.
func TestRLSPolicyFunctionsRejectReplayWithinOneMessage(t *testing.T) {
	f := newRLSFixture(t)
	id := useJoinRuleForAllOperations(t, f)

	user, err := f.app.FindRecordById("users", f.user1.Id)
	if err != nil {
		t.Fatal(err)
	}

	replay := fmt.Sprintf(`DO $do$
		DECLARE kept jsonb;
		BEGIN
			kept := ruxbase_rls.auth_snapshot();
			IF NOT ruxbase_rls."rls_%[1]s_list"('%[2]s', kept) THEN
				RAISE EXCEPTION 'the fresh snapshot must match';
			END IF;
			PERFORM pg_sleep(1);
			IF ruxbase_rls."rls_%[1]s_list"('%[2]s', kept) THEN
				RAISE EXCEPTION 'replayed snapshot accepted after the revocation';
			END IF;
		END
		$do$`, f.related.Id, id)

	committed := make(chan error, 1)
	err = tests.RunWithRLSRole(f.app, core.RLSAuthenticatedRole, f.token1, func(txApp core.App) error {
		go func() {
			time.Sleep(rlsStatementDelay)
			user.RefreshTokenKey()
			committed <- f.app.Save(user)
		}()

		_, err := txApp.DB().NewQuery(replay).Execute()
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := <-committed; err != nil {
		t.Fatal(err)
	}
}

// An operator script can grant every function of the schema (eg. after a
// restore). That must not let a role choose the identity, and the next
// install restores the intended privileges.
func TestRLSBlanketFunctionGrantDoesNotAllowForgery(t *testing.T) {
	f := newRLSFixture(t)
	calls := policyCalls(t, f, useJoinRuleForAllOperations(t, f))

	grant := "GRANT EXECUTE ON ALL FUNCTIONS IN SCHEMA ruxbase_rls TO ruxbase_anon, ruxbase_authenticated, ruxbase_api"
	if _, err := f.app.DB().NewQuery(grant).Execute(); err != nil {
		t.Fatal(err)
	}

	err := tests.RunWithRLSRole(f.app, core.RLSAnonRole, "", func(txApp core.App) error {
		// only these two may read the signing key: auth_snapshot signs the claims
		// of the verified token and auth_checked verifies a provided snapshot
		var keyUsers string
		err := txApp.DB().NewQuery(`
			SELECT coalesce(string_agg(p.oid::regprocedure::text, ',' ORDER BY p.proname DESC), '')
			FROM pg_proc p
			WHERE p.pronamespace = 'ruxbase_rls'::regnamespace AND p.prosrc LIKE '%snapshot_key%'
		`).Row(&keyUsers)
		if err != nil {
			return err
		}
		if expected := "ruxbase_rls.auth_snapshot(),ruxbase_rls.auth_checked(jsonb)"; keyUsers != expected {
			t.Errorf("Expected only %q to use the signing key, got %q", expected, keyUsers)
		}

		var checked *string
		forged := `{"token":null,"auth":{"id":"` + f.user1.Id + `","collectionId":"` + f.user1.Collection().Id + `"},"exp":9999999999,"mac":"00"}`
		if err := txApp.DB().NewQuery("SELECT ruxbase_rls.auth_checked({:s}::jsonb)::text").
			Bind(dbx.Params{"s": forged}).Row(&checked); err != nil {
			return err
		}
		if checked != nil {
			t.Errorf("auth_checked returned a forged identity: %s", *checked)
		}
		for name, query := range calls {
			if callPolicy(t, txApp, query, forged) {
				t.Errorf("%s accepted a forged snapshot", name)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	if err := f.app.RunInTransaction(core.InstallRLS); err != nil {
		t.Fatal(err)
	}
	for _, role := range []string{core.RLSAnonRole, core.RLSAuthenticatedRole, core.RLSAPIRole} {
		var granted []string
		err := f.app.DB().NewQuery(`
			SELECT p.proname FROM pg_proc p
			WHERE p.pronamespace = 'ruxbase_rls'::regnamespace AND NOT starts_with(p.proname, 'rls_')
				AND has_function_privilege({:role}, p.oid, 'EXECUTE')
			ORDER BY p.proname
		`).Bind(dbx.Params{"role": role}).Column(&granted)
		if err != nil {
			t.Fatal(err)
		}
		if want := []string{"auth", "auth_snapshot", "set_claims", "tenant"}; !slices.Equal(granted, want) {
			t.Errorf("%s can execute %v, want %v", role, granted, want)
		}
	}
}
