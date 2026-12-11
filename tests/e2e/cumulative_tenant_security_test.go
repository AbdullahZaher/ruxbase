package e2e_test

import (
	"errors"
	"fmt"
	"net/url"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"github.com/AbdullahZaher/ruxbase/tests"
	"github.com/AbdullahZaher/ruxbase/tools/security"
	"github.com/jackc/pgx/v5/pgconn"
	"net/http"
	"testing"

	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/AbdullahZaher/ruxbase/tools/types"
)

// F03: the database guard covers the entire cascade transaction, not a graph
// preflight that can miss indirect references or concurrent schema changes.
func TestCumulativeTenant_UnscopedDeletionCannotMutateScopedRecords(t *testing.T) {
	for _, indirect := range []bool{false, true} {
		for _, cascade := range []bool{false, true} {
			t.Run(fmt.Sprintf("indirect=%t/cascade=%t", indirect, cascade), func(t *testing.T) {
				s := newTenantScopedSetup(t)
				root := core.NewBaseCollection("f03root")
				root.DeleteRule = types.Pointer(gatewaySignedInRule)
				saveModel(t, s.app, root)
				rootRecord := core.NewRecord(root)
				saveModel(t, s.app, rootRecord)
				target, targetRecord := root, rootRecord
				if indirect {
					middle := core.NewBaseCollection("f03middle")
					middle.Fields.Add(&core.RelationField{Name: "root", CollectionId: root.Id, MaxSelect: 1, CascadeDelete: true})
					saveModel(t, s.app, middle)
					middleRecord := core.NewRecord(middle)
					middleRecord.Set("root", rootRecord.Id)
					saveModel(t, s.app, middleRecord)
					target, targetRecord = middle, middleRecord
				}
				child := core.NewBaseCollection("f03child")
				child.Fields.Add(&core.TextField{Name: core.TenantIdField}, &core.RelationField{Name: "parent", CollectionId: target.Id, MaxSelect: 1, CascadeDelete: cascade})
				setTenantScoped(t, child)
				saveModel(t, s.app, child)
				childRecord := core.NewRecord(child)
				childRecord.Set(core.TenantIdField, s.tenantB)
				childRecord.Set("parent", targetRecord.Id)
				saveModel(t, s.app, childRecord)
				url := "/api/collections/f03root/records/" + rootRecord.Id
				res := gatewayRequest(s.mux, http.MethodDelete, url, s.token, s.tenantA, nil)
				if res.Code != http.StatusBadRequest {
					t.Fatalf("expected blocked cascade, got %d: %s", res.Code, res.Body.String())
				}
				if _, err := s.app.FindRecordById(root, rootRecord.Id); err != nil {
					t.Fatalf("root deletion did not roll back: %v", err)
				}
				if _, err := s.app.FindRecordById(target, targetRecord.Id); err != nil {
					t.Fatalf("intermediate deletion did not roll back: %v", err)
				}
				got, err := s.app.FindRecordById(child, childRecord.Id)
				if err != nil || got.GetString("parent") != targetRecord.Id {
					t.Fatalf("scoped child changed: %v", err)
				}
				admin, err := s.app.FindAuthRecordByEmail(core.CollectionNameSuperusers, "test@example.com")
				if err != nil {
					t.Fatal(err)
				}
				token, err := admin.NewAuthToken()
				if err != nil {
					t.Fatal(err)
				}
				res = gatewayRequest(s.mux, http.MethodDelete, url, token, "", nil)
				if res.Code != http.StatusNoContent {
					t.Fatalf("administrative deletion blocked: %d: %s", res.Code, res.Body.String())
				}
			})
		}
	}
}

func TestCumulativeTenant_LegacyAnonymousCannotClaimTenantAndServiceNeedsScope(t *testing.T) {
	app, _ := newGatewayTestApp(t)
	tenant, err := app.CreateTenant("F04", "f04")
	if err != nil {
		t.Fatal(err)
	}
	col := core.NewBaseCollection("f04legacy")
	public := types.Pointer("")
	col.ListRule, col.CreateRule, col.DeleteRule = public, public, public
	col.Fields.Add(&core.TextField{Name: core.TenantIdField}, &core.TextField{Name: "secret", Hidden: true})
	saveModel(t, app, col)
	if err := app.EnableTenantRLS(col.Name); err != nil {
		t.Fatal(err)
	}
	row := core.NewRecord(col)
	row.Set(core.TenantIdField, tenant.Id)
	row.Set("secret", "private")
	saveModel(t, app, row)
	err = app.RunInScopedTransaction(core.TransactionScope{Role: core.RLSAnonRole, TenantID: tenant.Id}, func(tx core.App) error {
		if total := gatewayCount(t, tx, "SELECT count(*) FROM f04legacy"); total != 0 {
			t.Errorf("anonymous tenant setting disclosed %d rows", total)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if total := gatewayCount(t, app, "SELECT count(*) FROM information_schema.column_privileges WHERE table_name='f04legacy' AND column_name='secret' AND grantee IN ('ruxbase_anon','ruxbase_authenticated')"); total != 0 {
		t.Errorf("hidden column granted: %d", total)
	}
	account, key, err := app.CreateServiceAccount("f04service", tenant.Id, "", nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	principal, err := app.AuthenticateServiceAccount(key, tenant.Id)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := app.QueryExposedTable(principal, col.Name, core.TableQueryParams{}); err == nil {
		t.Fatal("service without read scope was allowed")
	}
	account.Scopes = types.JSONArray[string]{"records:read"}
	if err := app.NonconcurrentDB().Model(account).Update("Scopes"); err != nil {
		t.Fatal(err)
	}
	principal, err = app.AuthenticateServiceAccount(key, tenant.Id)
	if err != nil {
		t.Fatal(err)
	}
	got, err := app.QueryExposedTable(principal, col.Name, core.TableQueryParams{})
	if err != nil || got.TotalItems != 1 {
		t.Fatalf("verified read-only service denied: %v", err)
	}
	if _, err := app.BulkDeleteExposedTable(principal, col.Name, []string{row.Id}); err == nil {
		t.Fatal("read-only service could delete")
	}
	if err := app.RevokeServiceAccount(account.Id); err != nil {
		t.Fatal(err)
	}
	if _, err := app.QueryExposedTable(principal, col.Name, core.TableQueryParams{}); err == nil {
		t.Fatal("revoked service principal accepted")
	}
	if err := core.UpgradeTenantRLSPolicies(app); err != nil {
		t.Fatal(err)
	}
	if _, err := app.FindRecordById(col, row.Id); err != nil {
		t.Fatal("policy upgrade lost data", err)
	}
}

// F04 requires a distinct login: SET ROLE on the table-owner connection alone
// cannot establish whether a caller can manufacture tokenless tenant authority.
func TestCumulativeTenant_ExternalLoginCannotClaimLegacyTenant(t *testing.T) {
	fixture, err := tests.NewFixturesTestDatabase()
	if err != nil {
		t.Fatal(err)
	}
	defer tests.DropTestDatabase(fixture.Name)
	app, err := tests.NewTestAppWithConfig(core.BaseAppConfig{DatabaseURL: fixture.URL})
	if err != nil {
		t.Fatal(err)
	}
	defer app.Cleanup()
	tenantA, err := app.CreateTenant("External Alpha", "f04-external-a")
	if err != nil {
		t.Fatal(err)
	}
	tenantB, err := app.CreateTenant("External Beta", "f04-external-b")
	if err != nil {
		t.Fatal(err)
	}
	member, _ := newGatewayUser(t, app, "f04-external@example.com")
	if _, err := app.AddTenantMember(tenantA.Id, member.Id, core.RoleMember); err != nil {
		t.Fatal(err)
	}
	token, err := member.NewRLSToken(time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	col := core.NewBaseCollection("f04external")
	col.ListRule, col.CreateRule, col.UpdateRule, col.DeleteRule = types.Pointer(""), types.Pointer(""), types.Pointer(""), types.Pointer("")
	col.Fields.Add(&core.TextField{Name: core.TenantIdField}, &core.TextField{Name: "secret", Hidden: true})
	saveModel(t, app, col)
	if err := app.EnableTenantRLS(col.Name); err != nil {
		t.Fatal(err)
	}
	for _, tenant := range []string{tenantA.Id, tenantB.Id} {
		row := core.NewRecord(col)
		row.Set(core.TenantIdField, tenant)
		row.Set("secret", "private")
		saveModel(t, app, row)
	}
	login := "ruxbase_f04_" + security.RandomStringWithAlphabet(10, "abcdefghijklmnopqrstuvwxyz0123456789")
	password := security.RandomString(24)
	// Identifiers/password use bounded generated alphanumerics, no customer input.
	gatewayExec(t, app, fmt.Sprintf("CREATE ROLE %s LOGIN NOSUPERUSER NOBYPASSRLS NOREPLICATION PASSWORD '%s'", login, password), nil)
	defer func() {
		if _, err := app.DB().NewQuery("DROP ROLE " + login).Execute(); err != nil {
			t.Errorf("failed to remove F04 login: %v", err)
		}
	}()
	gatewayExec(t, app, fmt.Sprintf("GRANT %s, %s TO %s", core.RLSAnonRole, core.RLSAuthenticatedRole, login), nil)
	u, err := url.Parse(fixture.URL)
	if err != nil {
		t.Fatal(err)
	}
	u.User = url.UserPassword(login, password)
	external, err := dbx.Open("pgx", u.String())
	if err != nil {
		t.Fatal("could not open disposable external-login connection")
	}
	defer external.Close()
	external.DB().SetMaxOpenConns(1)
	var session, owner string
	if err := external.NewQuery("SELECT session_user::text").Row(&session); err != nil {
		t.Fatal("external login authentication failed")
	}
	if err := app.DB().NewQuery("SELECT pg_get_userbyid(relowner) FROM pg_class WHERE oid = 'f04external'::regclass").Row(&owner); err != nil {
		t.Fatal(err)
	}
	if session != login || session == owner {
		t.Fatalf("test needs genuine non-owner session identity; session=%s owner=%s", session, owner)
	}
	for _, role := range []string{core.RLSAnonRole, core.RLSAuthenticatedRole} {
		for _, tenant := range []string{tenantA.Id, tenantB.Id} {
			err := external.Transactional(func(tx *dbx.Tx) error {
				if _, err := tx.NewQuery("SELECT set_config('role', {:role}, true), set_config('ruxbase.tenant_id', {:tenant}, true), set_config('ruxbase.token', '', true)").Bind(dbx.Params{"role": role, "tenant": tenant}).Execute(); err != nil {
					return err
				}
				var total int
				if err := tx.NewQuery("SELECT count(*) FROM f04external").Row(&total); err != nil {
					return err
				}
				if total != 0 {
					t.Errorf("%s claimed tenant %s without proof: %d rows", role, tenant, total)
				}
				for _, statement := range []string{"UPDATE f04external SET tenant_id=tenant_id", "DELETE FROM f04external"} {
					result, err := tx.NewQuery(statement).Execute()
					if err != nil {
						return err
					}
					affected, err := result.RowsAffected()
					if err != nil {
						return err
					}
					if affected != 0 {
						t.Errorf("%s allowed %s: %d rows", role, statement, affected)
					}
				}
				_, err := tx.NewQuery("INSERT INTO f04external (id,tenant_id) VALUES ('f04forged000001',{:tenant})").Bind(dbx.Params{"tenant": tenant}).Execute()
				return err
			})
			var denied *pgconn.PgError
			if !errors.As(err, &denied) || denied.Code != "42501" {
				t.Fatalf("%s: expected SQL authorization rejection, got %v", role, err)
			}
		}
	}
	// Positive control: the same restricted external login works with a valid
	// member token; the foreign-tenant selection still returns no rows.
	for _, tc := range []struct {
		tenant string
		want   int
	}{{tenantA.Id, 1}, {tenantB.Id, 0}} {
		err := external.Transactional(func(tx *dbx.Tx) error {
			if _, err := tx.NewQuery("SELECT set_config('role', {:role}, true), set_config('ruxbase.tenant_id', {:tenant}, true), set_config('ruxbase.token', {:token}, true)").Bind(dbx.Params{"role": core.RLSAuthenticatedRole, "tenant": tc.tenant, "token": token}).Execute(); err != nil {
				return err
			}
			var total int
			if err := tx.NewQuery("SELECT count(*) FROM f04external").Row(&total); err != nil {
				return err
			}
			if total != tc.want {
				t.Errorf("verified member tenant %s: got %d want %d", tc.tenant, total, tc.want)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if total := gatewayCount(t, app, "SELECT count(*) FROM f04external"); total != 2 {
		t.Fatalf("external mutation attempts changed fixture: %d rows", total)
	}
}

// An anonymous HTTP/gateway query uses the application login with SET LOCAL
// ROLE. The owner's session identity alone must not activate the trusted service
// exception through an otherwise-public collection SELECT policy.
func TestCumulativeTenant_OwnerSessionAnonymousRoleCannotClaimTenant(t *testing.T) {
	app, _ := newGatewayTestApp(t)
	tenant, err := app.CreateTenant("Owner-session negative", "f04-owner-anon")
	if err != nil {
		t.Fatal(err)
	}
	col := core.NewBaseCollection("f04owneranon")
	col.ListRule, col.CreateRule, col.UpdateRule, col.DeleteRule = types.Pointer(""), types.Pointer(""), types.Pointer(""), types.Pointer("")
	col.Fields.Add(&core.TextField{Name: core.TenantIdField})
	saveModel(t, app, col)
	if err := app.EnableTenantRLS(col.Name); err != nil {
		t.Fatal(err)
	}
	row := core.NewRecord(col)
	row.Set(core.TenantIdField, tenant.Id)
	saveModel(t, app, row)
	err = app.RunInScopedTransaction(core.TransactionScope{Role: core.RLSAnonRole, TenantID: tenant.Id}, func(tx core.App) error {
		var session, owner, role string
		if err := tx.DB().NewQuery("SELECT session_user::text, pg_get_userbyid(relowner), current_user::text FROM pg_class WHERE oid = 'f04owneranon'::regclass").Row(&session, &owner, &role); err != nil {
			return err
		}
		if session != owner || role != core.RLSAnonRole {
			t.Fatalf("incorrect owner-session negative fixture: session=%s owner=%s role=%s", session, owner, role)
		}
		if total := gatewayCount(t, tx, "SELECT count(*) FROM f04owneranon"); total != 0 {
			t.Errorf("owner-session anonymous role disclosed %d rows", total)
		}
		for _, statement := range []string{"UPDATE f04owneranon SET tenant_id=tenant_id", "DELETE FROM f04owneranon"} {
			result, err := tx.DB().NewQuery(statement).Execute()
			if err != nil {
				return err
			}
			affected, err := result.RowsAffected()
			if err != nil {
				return err
			}
			if affected != 0 {
				t.Errorf("owner-session anonymous role changed %d rows with %s", affected, statement)
			}
		}
		_, err := tx.DB().NewQuery("INSERT INTO f04owneranon (id,tenant_id) VALUES ('f04ownerforged1',{:tenant})").Bind(dbx.Params{"tenant": tenant.Id}).Execute()
		return err
	})
	var denied *pgconn.PgError
	if !errors.As(err, &denied) || denied.Code != "42501" {
		t.Fatalf("expected owner-session anonymous insert denial, got %v", err)
	}
	if total := gatewayCount(t, app, "SELECT count(*) FROM f04owneranon"); total != 1 {
		t.Fatalf("anonymous attempts changed owner inventory: %d", total)
	}
}
