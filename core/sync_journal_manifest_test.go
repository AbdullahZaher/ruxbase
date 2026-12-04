package core_test

import (
	"errors"
	"slices"
	"sync"
	"testing"

	"ganigeorgiev.com/pocketbase/dbx"
	"github.com/AbdullahZaher/ruxbase/internal/syncjournal"
	"github.com/jackc/pgx/v5/pgconn"
)

func TestPostgreSQL_SyncJournalManifestAcknowledgment(t *testing.T) {
	_, db, ctx := newCaptureFixture(t)
	scope := syncjournal.CursorScope{Generation: "epoch-1", Principal: "user-a", Tenant: "tenant-a", Collection: "records", PolicyRevision: "policy-1"}
	makeVisibility := func(scope syncjournal.CursorScope, snapshot string, ids ...string) syncjournal.Visibility {
		t.Helper()
		v, err := syncjournal.NewVisibility(scope, snapshot, ids)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	open := func(scope syncjournal.CursorScope) string {
		t.Helper()
		id, err := syncjournal.OpenManifestStream(ctx, db, scope)
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	stream := open(scope)
	first := makeVisibility(scope, "100:103:100", "removed", "kept")

	// Independent connections racing the same initial delivery must agree.
	var wg sync.WaitGroup
	var deliveries [2]syncjournal.ManifestDelivery
	var errs [2]error
	for i := range deliveries {
		wg.Add(1)
		go func() {
			defer wg.Done()
			deliveries[i], errs[i] = syncjournal.StageManifest(ctx, db, stream, "", first)
		}()
	}
	wg.Wait()
	a := deliveries[0]
	if errs[0] != nil || errs[1] != nil || a.AckID == "" || a.AckID != deliveries[1].AckID ||
		!slices.Equal(a.Delta.Visible, []string{"kept", "removed"}) || len(a.Delta.Removed) != 0 {
		t.Fatalf("initial delivery not stable: %+v %+v %v", deliveries[0], deliveries[1], errs)
	}
	changed := makeVisibility(scope, "103:108:104", "kept", "new")
	if got, err := syncjournal.StageManifest(ctx, db, stream, "", changed); !errors.Is(err, syncjournal.ErrManifestReset) || got.AckID != "" || len(got.Delta.Visible) != 0 {
		t.Fatalf("changed pending set was disclosed: %+v %v", got, err)
	}
	if err := syncjournal.AcknowledgeManifest(ctx, db, scope, stream, a.AckID); err != nil {
		t.Fatal(err)
	}
	if err := syncjournal.AcknowledgeManifest(ctx, db, scope, stream, a.AckID); err != nil {
		t.Fatalf("duplicate ack rejected: %v", err)
	}
	b, err := syncjournal.StageManifest(ctx, db, stream, a.AckID, changed)
	if err != nil || b.AckID == a.AckID || !slices.Equal(b.Delta.Visible, []string{"kept", "new"}) || !slices.Equal(b.Delta.Removed, []string{"removed"}) {
		t.Fatalf("acknowledged delta incorrect: %+v %v", b, err)
	}
	if _, err := syncjournal.StageManifest(ctx, db, stream, b.AckID, changed); !errors.Is(err, syncjournal.ErrManifestConflict) {
		t.Fatalf("unacknowledged position accepted: %v", err)
	}

	// A token from another stream or scope cannot advance or read this stream.
	otherStream := open(scope)
	if err := syncjournal.AcknowledgeManifest(ctx, db, scope, otherStream, b.AckID); !errors.Is(err, syncjournal.ErrManifestConflict) {
		t.Fatalf("cross-stream acknowledgment accepted: %v", err)
	}
	for _, other := range []syncjournal.CursorScope{
		{Generation: "epoch-2", Principal: scope.Principal, Tenant: scope.Tenant, Collection: scope.Collection, PolicyRevision: scope.PolicyRevision},
		{Generation: scope.Generation, Principal: "user-b", Tenant: scope.Tenant, Collection: scope.Collection, PolicyRevision: scope.PolicyRevision},
		{Generation: scope.Generation, Principal: scope.Principal, Tenant: "tenant-b", Collection: scope.Collection, PolicyRevision: scope.PolicyRevision},
		{Generation: scope.Generation, Principal: scope.Principal, Tenant: scope.Tenant, Collection: "other", PolicyRevision: scope.PolicyRevision},
		{Generation: scope.Generation, Principal: scope.Principal, Tenant: scope.Tenant, Collection: scope.Collection, PolicyRevision: "revoked"},
	} {
		if err := syncjournal.AcknowledgeManifest(ctx, db, other, stream, b.AckID); !errors.Is(err, syncjournal.ErrManifestReset) {
			t.Fatalf("foreign scope acknowledgment accepted: %v", err)
		}
		if got, err := syncjournal.StageManifest(ctx, db, stream, a.AckID, makeVisibility(other, changed.Snapshot(), "foreign")); !errors.Is(err, syncjournal.ErrManifestReset) || got.AckID != "" || len(got.Delta.Visible) != 0 {
			t.Fatalf("foreign scope obtained delivery: %+v %v", got, err)
		}
	}
	if err := syncjournal.AcknowledgeManifest(ctx, db, scope, stream, b.AckID); err != nil {
		t.Fatal(err)
	}
	if err := syncjournal.AcknowledgeManifest(ctx, db, scope, stream, a.AckID); !errors.Is(err, syncjournal.ErrManifestConflict) {
		t.Fatalf("stale ack accepted: %v", err)
	}

	// The state is persisted and not accessible through built-in RLS roles.
	for _, role := range []string{"ruxbase_anon", "ruxbase_authenticated", "ruxbase_api"} {
		var allowed bool
		if err := db.NewQuery("SELECT has_table_privilege({:role}, 'public._sync_manifest_streams', 'SELECT,INSERT,UPDATE,DELETE,TRUNCATE')").
			Bind(dbx.Params{"role": role}).WithContext(ctx).Row(&allowed); err != nil || allowed {
			t.Fatalf("restricted role has manifest access: %s %v %v", role, allowed, err)
		}
	}
	err = db.TransactionalContext(ctx, nil, func(tx *dbx.Tx) error {
		if _, err := tx.NewQuery("SET LOCAL ROLE ruxbase_authenticated").WithContext(ctx).Execute(); err != nil {
			return err
		}
		_, err := tx.NewQuery("SELECT ack_payload FROM public._sync_manifest_streams").WithContext(ctx).Execute()
		return err
	})
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "42501" {
		t.Fatalf("manifest direct read not denied: %v", err)
	}

	if _, err := db.NewQuery("UPDATE public._sync_manifest_streams SET expires_at = clock_timestamp() - interval '1 second' WHERE stream_id = {:id}").
		Bind(dbx.Params{"id": stream}).WithContext(ctx).Execute(); err != nil {
		t.Fatal(err)
	}
	if err := syncjournal.AcknowledgeManifest(ctx, db, scope, stream, b.AckID); !errors.Is(err, syncjournal.ErrManifestReset) {
		t.Fatalf("expired stream acknowledged: %v", err)
	}
	if _, err := syncjournal.StageManifest(ctx, db, stream, b.AckID, changed); !errors.Is(err, syncjournal.ErrManifestReset) {
		t.Fatalf("expired stream staged: %v", err)
	}
	if count, err := syncjournal.CleanupExpiredManifestStreams(ctx, db, 1); err != nil || count != 1 {
		t.Fatalf("bounded cleanup: %d %v", count, err)
	}
	if _, err := syncjournal.StageManifest(ctx, db, otherStream, "", first); err != nil {
		t.Fatalf("cleanup removed active stream: %v", err)
	}
}
