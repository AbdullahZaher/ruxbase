package core

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"

	"ganigeorgiev.com/pocketbase/dbx"
	"github.com/AbdullahZaher/ruxbase/internal/syncjournal"
)

// ReadExperimentalSyncVisibility is an internal qualification adapter for
// explicitly captured tenant-scoped base collections with an empty ListRule.
// It is NOT an API endpoint. The caller must authenticate auth anew for every
// request and supply the authoritative generation and policy revision.
// Arbitrary rules, auth collections, custom list/enrich hooks and other
// principal types are deliberately outside this identifier-only prototype.
func ReadExperimentalSyncVisibility(ctx context.Context, app App, auth *Record, tenantID, collectionID, generation, policyRevision string) (syncjournal.Visibility, error) {
	if app == nil || app.IsTransactional() || auth == nil || auth.Collection() == nil ||
		!auth.Collection().IsAuth() || auth.Collection().Name != "users" || auth.IsSuperuser() ||
		tenantID == "" || collectionID == "" || generation == "" || policyRevision == "" {
		return syncjournal.Visibility{}, ErrTenantAccessDenied
	}

	var result syncjournal.Visibility
	err := app.RunInTransactionWithContext(ctx, func(txApp App) error {
		if _, err := txApp.DB().NewQuery("SET TRANSACTION ISOLATION LEVEL REPEATABLE READ, READ ONLY").
			WithContext(ctx).Execute(); err != nil {
			return err
		}
		snapshot, err := syncjournal.Snapshot(ctx, txApp.DB())
		if err != nil {
			return err
		}

		// Re-read the identity and collection metadata in this snapshot,
		// rather than treating request auth or collection cache as authority.
		authCol, err := txApp.FindCollectionByNameOrId(auth.Collection().Id)
		if err != nil || authCol.Id != auth.Collection().Id || !authCol.IsAuth() || authCol.Name != "users" {
			return ErrTenantAccessDenied
		}
		fresh, err := txApp.FindRecordById(authCol, auth.Id)
		if err != nil || fresh.TokenKey() != auth.TokenKey() || authCol.AuthToken.Secret != auth.Collection().AuthToken.Secret {
			return ErrTenantAccessDenied
		}
		// The qualification reader supports canonical human users only.
		// Read the same active tenant and membership predicates directly
		// in this snapshot: the general IAM helpers may run lazy DDL on
		// a cold node, which is forbidden inside a read-only transaction.
		// Missing tables or rows must fail closed, never initialize IAM here.
		tenant := &Tenant{}
		err = txApp.DB().NewQuery("SELECT * FROM public._tenants WHERE id = {:tenant}").
			Bind(dbx.Params{"tenant": tenantID}).WithContext(ctx).One(tenant)
		if err != nil || tenant.Id != tenantID || tenant.Status != TenantStatusActive {
			return ErrTenantAccessDenied
		}
		member := &TenantMembership{}
		err = txApp.DB().NewQuery("SELECT * FROM public._tenant_memberships WHERE tenant_id = {:tenant} AND user_id = {:user}").
			Bind(dbx.Params{"tenant": tenantID, "user": fresh.Id}).WithContext(ctx).One(member)
		if err != nil || member.TenantId != tenantID || member.UserId != fresh.Id ||
			member.Status != MembershipStatusActive {
			return ErrTenantAccessDenied
		}

		col, err := txApp.FindCollectionByNameOrId(collectionID)
		if err != nil || col.Id != collectionID || !col.IsBase() || col.System ||
			col.ListRule == nil || *col.ListRule != "" || col.Fields.GetByName(TenantIdField) == nil {
			return ErrTenantAccessDenied
		}

		if _, ok := col.Fields.GetByName(TenantIdField).(*TextField); !ok {
			return ErrTenantAccessDenied
		}

		// Verify that the current source relation is explicitly registered.
		// Schema lifecycle/trigger replacement is still a separate gate.
		var captured struct {
			Qualified  string `db:"qualified"`
			Generation string `db:"generation"`
		}
		err = txApp.DB().NewQuery(`
			SELECT format('%I.%I', n.nspname, c.relname) AS qualified, r.generation::text AS generation
			FROM public._sync_capture_registry r
			JOIN pg_catalog.pg_class c ON c.oid = r.relation_id
			JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
			WHERE r.collection_id = {:collection} AND n.nspname = 'public'
				AND c.relname = {:name} AND c.relkind = 'r' AND c.relpersistence = 'p'
				AND NOT c.relispartition
				AND (SELECT count(*) FROM pg_catalog.pg_trigger t
					WHERE t.tgrelid = c.oid AND t.tgname IN ('ruxbase_sync_capture', 'ruxbase_sync_no_truncate')
						AND t.tgenabled IN ('O', 'A')
						AND t.tgfoid = 'public._sync_capture_row()'::regprocedure
						AND ((t.tgname = 'ruxbase_sync_capture' AND t.tgtype = 29)
							OR (t.tgname = 'ruxbase_sync_no_truncate' AND t.tgtype = 34))) = 2
		`).Bind(dbx.Params{"collection": col.Id, "name": col.Name}).WithContext(ctx).One(&captured)
		if err != nil {
			return err
		}

		// Bind observable authorization metadata without storing auth secrets
		// or deleted record bodies in the manifest. The external revision is
		// still required for policies not represented by these fields.
		revisionData, err := json.Marshal([]string{
			policyRevision, tenant.Id, tenant.Updated.String(),
			member.Id, member.Role, member.Updated.String(),
			col.Id, col.Updated.String(), authCol.Id, authCol.Updated.String(),
			fresh.TokenKey(), authCol.AuthToken.Secret,
		})
		if err != nil {
			return err
		}
		revision := sha256.Sum256(revisionData)
		captureGeneration := sha256.Sum256([]byte(generation + ":" + captured.Generation))
		scope := syncjournal.CursorScope{
			Generation: hex.EncodeToString(captureGeneration[:]), Principal: authCol.Id + ":" + fresh.Id,
			Tenant: tenantID, Collection: col.Id, PolicyRevision: hex.EncodeToString(revision[:]),
		}

		var rows []struct {
			ID string `db:"id"`
		}
		read := func(readApp App) error {
			return readApp.DB().NewQuery("SELECT left(id, 257) AS id FROM " + captured.Qualified +
				" WHERE tenant_id = {:tenant} ORDER BY id COLLATE \"C\" LIMIT {:limit}").
				Bind(dbx.Params{"tenant": tenantID, "limit": syncjournal.MaxBaselineIDs + 1}).
				WithContext(ctx).All(&rows)
		}
		// Unlike the ordinary API fallback, refuse an unsupported strict
		// policy rather than running this experimental reader as the owner.
		if txApp.IsRLSStrict() {
			if !RLSRuleTranslatable(txApp, col, RLSRuleList) {
				return ErrTenantAccessDenied
			}
			err = RunAsRLSRole(txApp, fresh, RLSRuleList, read)
		} else {
			err = read(txApp)
		}
		if err != nil {
			return err
		}
		ids := make([]string, 0, len(rows))
		for _, row := range rows {
			ids = append(ids, row.ID)
		}
		result, err = syncjournal.NewVisibility(scope, snapshot, ids)
		return err
	})
	if err != nil {
		return syncjournal.Visibility{}, err
	}
	if result.Snapshot() == "" {
		return syncjournal.Visibility{}, errors.New("missing sync visibility snapshot")
	}
	return result, nil
}
