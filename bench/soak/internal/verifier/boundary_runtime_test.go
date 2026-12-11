package verifier

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	neturl "net/url"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/AbdullahZaher/ruxbase/bench/soak/internal/recovery"
	"github.com/AbdullahZaher/ruxbase/core"
)

// baselinePage reads one authorized REST page (ascending creation order keeps later inserts at the tail).
func (rt *deliveryRuntime) baselinePage(page, perPage int, into map[string]recovery.RecordVersion) (items int) {
	rt.t.Helper()
	// The fixture's list rule only requires authentication, so the authorized baseline is scoped by tenant.
	url := fmt.Sprintf("%s/api/collections/del_items/records?page=%d&perPage=%d&sort=id&filter=%s", rt.server.URL, page, perPage,
		neturl.QueryEscape("tenant_id='"+rt.tenantA+"'"))
	req, _ := http.NewRequest(http.MethodGet, url, nil)
	req.Header.Set("Authorization", rt.tokenA)
	req.Header.Set("X-Tenant-Id", rt.tenantA)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		rt.t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	var body struct {
		TotalItems int `json:"totalItems"`
		Items      []struct {
			ID       string `json:"id"`
			Updated  string `json:"updated"`
			Label    string `json:"label"`
			TenantID string `json:"tenant_id"`
		} `json:"items"`
	}
	if resp.StatusCode != http.StatusOK || json.Unmarshal(raw, &body) != nil {
		rt.t.Fatalf("baseline page %d: %d %s", page, resp.StatusCode, raw)
	}
	for _, it := range body.Items {
		if it.TenantID != rt.tenantA {
			rt.t.Fatalf("baseline exposed tenant %s record %s", it.TenantID, it.ID)
		}
		into[it.ID] = recovery.RecordVersion{Version: it.Updated, Digest: it.Label}
	}
	return len(body.Items)
}

func (rt *deliveryRuntime) baseline(perPage int) map[string]recovery.RecordVersion {
	out := map[string]recovery.RecordVersion{}
	// Paginate until a short page: concurrent inserts change the total while pages are read.
	for page := 1; rt.baselinePage(page, perPage, out) == perPage; page++ {
	}
	return out
}

// finalState reads the authorized end state directly from the database model, independent of REST and SSE.
func (rt *deliveryRuntime) finalState() map[string]recovery.RecordVersion {
	recs, err := rt.app.FindRecordsByFilter(rt.col, "tenant_id = {:t}", "", 0, 0, map[string]any{"t": rt.tenantA})
	if err != nil {
		rt.t.Fatal(err)
	}
	out := map[string]recovery.RecordVersion{}
	for _, r := range recs {
		out[r.Id] = recovery.RecordVersion{Version: r.GetString("updated"), Digest: r.GetString("label")}
	}
	return out
}

func (rt *deliveryRuntime) authorizedAtEnd() bool {
	m, err := rt.app.GetTenantMembership(rt.tenantA, rt.userA)
	if err != nil || m == nil || m.Status != core.MembershipStatusActive {
		return false
	}
	u, err := rt.app.FindRecordById("users", rt.userA)
	if err != nil {
		return false
	}
	_, err = rt.app.FindAuthRecordByToken(rt.tokenA, core.TokenTypeAuth)
	return err == nil && u != nil
}

type boundaryRun struct {
	in recovery.BoundaryInput
}

// runBoundaryRecovery performs one real recovery under concurrent create/update (and tail deletes).
func (rt *deliveryRuntime) runBoundaryRecovery(perPage int, midBaseline func()) boundaryRun {
	for i := 0; i < 12; i++ { // pre-bind state spanning several pages
		rt.create(rt.tenantA, fmt.Sprintf("pre-%d", i))
	}
	rt.create(rt.tenantB, "pre-b")

	stop := make(chan struct{})
	var stopOnce sync.Once
	stopWriters := func() { stopOnce.Do(func() { close(stop) }) }
	rt.t.Cleanup(stopWriters) // a failing test must never leave writers running
	// Deletes shift later pages up and can hide a surviving pre-bind record from a paginated
	// baseline (the hazard TestPostgreSQL_RecoveryBoundaryDetectsPaginationSkip... proves is detected),
	// so the churn deletes only once the baseline has been read.
	var allowDelete atomic.Bool
	var wg sync.WaitGroup
	for w := 0; w < 2; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			var mine []string
			for i := 0; ; i++ {
				select {
				case <-stop:
					return
				default:
				}
				tenant := rt.tenantA
				if i%4 == 3 {
					tenant = rt.tenantB
				}
				id := rt.create(tenant, fmt.Sprintf("w%d-%d", w, i))
				if tenant == rt.tenantA {
					mine = append(mine, id)
				}
				switch {
				case i%3 == 1 && len(mine) > 0:
					time.Sleep(2 * time.Millisecond) // distinct "updated" versions (millisecond precision)
					rt.update(mine[len(mine)-1], fmt.Sprintf("u%d-%d", w, i))
				case allowDelete.Load() && i%2 == 0 && len(mine) > 1: // delete only a record created after the bind
					rt.remove(mine[0])
					mine = mine[1:]
				}
				time.Sleep(4 * time.Millisecond)
			}
		}(w)
	}
	time.Sleep(40 * time.Millisecond)

	conn := rt.open("") // returns after the bind response
	base := rt.baseline(perPage)
	allowDelete.Store(true)
	if midBaseline != nil {
		midBaseline()
	}
	time.Sleep(250 * time.Millisecond)
	stopWriters()
	wg.Wait()
	time.Sleep(400 * time.Millisecond) // let the stream drain
	conn.close()
	bundle := rt.bundle(conn)
	chain := rt.chain(bundle)
	return boundaryRun{in: recovery.BoundaryInput{
		Connection: bundle, Chain: recovery.ReconcileChain(chain), Journal: chain.Journal,
		BaselineAfterBind: true, Baseline: base, Final: rt.finalState(), AuthorizedAtEnd: rt.authorizedAtEnd(),
	}}
}

func TestPostgreSQL_RecoveryBoundaryUnderChurn_PositiveAndNegative(t *testing.T) {
	for _, strict := range []bool{false, true} {
		t.Run(fmt.Sprintf("strict_rls_%t", strict), func(t *testing.T) {
			rt := newDeliveryRuntime(t, strict)
			run := rt.runBoundaryRecovery(5, nil)
			if len(run.in.Baseline) < 12 {
				t.Fatalf("multi-page baseline not exercised: %d records", len(run.in.Baseline))
			}
			rep := recovery.VerifyBoundary(run.in)
			if run.in.Chain.Verdict != recovery.VerdictComplete {
				// An unexplained gap (see the churn test) leaves the recovery unresolved: never credited.
				if rep.Verdict == recovery.BoundaryVerified {
					t.Fatalf("recovery credited despite an incomplete stream: %+v", rep)
				}
				t.Skipf("stream incomplete in this run (%s); credit correctly withheld", run.in.Chain.Verdict)
			}
			if rep.Verdict != recovery.BoundaryVerified {
				t.Fatalf("authoritative recovery was not verified: %+v", rep)
			}

			clone := func() recovery.BoundaryInput {
				raw, _ := json.Marshal(run.in)
				var in recovery.BoundaryInput
				_ = json.Unmarshal(raw, &in)
				return in
			}
			neg := []struct {
				name   string
				mutate func(*recovery.BoundaryInput)
			}{
				{"baseline not attested after bind", func(in *recovery.BoundaryInput) { in.BaselineAfterBind = false }},
				{"authorization revoked or rotated", func(in *recovery.BoundaryInput) { in.AuthorizedAtEnd = false }},
				{"stream incomplete", func(in *recovery.BoundaryInput) { in.Chain.Verdict = recovery.VerdictGap }},
				{"undelivered journal row", func(in *recovery.BoundaryInput) {
					in.Chain.MissingRows = []recovery.JournalRow{{ID: "x"}}
				}},
				{"independent final state differs", func(in *recovery.BoundaryInput) {
					for id := range in.Final {
						in.Final[id] = recovery.RecordVersion{Version: "9999", Digest: "forged"}
						break
					}
				}},
				{"baseline omitted a pre-bind record", func(in *recovery.BoundaryInput) {
					for id, v := range in.Baseline {
						// an untouched PRE-bind record: the stream cannot restore it (records created after
						// the bind also arrive as create frames, so omitting those is harmless)
						if f, ok := in.Final[id]; ok && f == v && strings.HasPrefix(v.Digest, "pre-") {
							delete(in.Baseline, id)
							return
						}
					}
					t.Skip("every baseline record changed during the run")
				}},
				{"baseline missing", func(in *recovery.BoundaryInput) { in.Baseline = nil }},
				{"recovery on a replay connection", func(in *recovery.BoundaryInput) {
					in.Connection.Observation.Replay = []recovery.ObsReplayWindow{{Window: "w", Decision: "complete"}}
				}},
			}
			for _, tc := range neg {
				t.Run(tc.name, func(t *testing.T) {
					in := clone()
					tc.mutate(&in)
					if got := recovery.VerifyBoundary(in); got.Verdict == recovery.BoundaryVerified {
						t.Fatalf("credited: %+v", got)
					}
				})
			}
			t.Run("reordered and duplicated frames are tolerated", func(t *testing.T) {
				in := clone()
				o := &in.Connection.Observation
				// positions in WRITE order (the order the client parsed them)
				order := make([]int, 0, len(o.Frames))
				for i, f := range o.Frames {
					if f.Written {
						order = append(order, i)
					}
				}
				sort.SliceStable(order, func(x, y int) bool { return o.Frames[order[x]].WriteSeq < o.Frames[order[y]].WriteSeq })
				var live []int // write-order positions of live data frames
				for pos, fi := range order {
					if o.Frames[fi].Origin == "live" {
						live = append(live, pos)
					}
				}
				// pick two live frames of DIFFERENT records: reordering them must not matter
				p, q := -1, -1
				for x := len(live) - 1; x > 0 && p < 0; x-- {
					for y := x - 1; y >= 0; y-- {
						if o.Frames[order[live[x]]].RecordID != o.Frames[order[live[y]]].RecordID {
							p, q = live[y], live[x]
							break
						}
					}
				}
				if p < 0 {
					t.Skip("not enough live frames of different records")
				}
				// swap the two frames in write order on the server side and in the parsed client stream
				lastWriteSeq := o.Frames[order[len(order)-1]].WriteSeq
				fp, fq := order[p], order[q]
				o.Frames[fp].WriteSeq, o.Frames[fq].WriteSeq = o.Frames[fq].WriteSeq, o.Frames[fp].WriteSeq
				c := in.Connection.Client
				c[p], c[q] = c[q], c[p]
				// One journal event can arrive under both the collection and record topics.
				dup := o.Frames[fq]
				dup.Name, dup.Seq, dup.WriteSeq = rt.col.Id+"/"+dup.RecordID, int64(len(o.Frames)+1), lastWriteSeq+1
				o.Frames = append(o.Frames, dup)
				dupCli := c[p]
				dupCli.Name = dup.Name
				in.Connection.Client = append(c, dupCli)
				reconcile := func() recovery.ChainReport {
					return recovery.ReconcileChain(recovery.ChainInput{
						Principal: rt.userA, Tenant: rt.tenantA, Connections: []recovery.ConnectionBundle{in.Connection},
						Journal: in.Journal, Authorize: rt.authorize,
					})
				}
				in.Chain = reconcile()
				if got := recovery.VerifyBoundary(in); got.Verdict != recovery.BoundaryVerified {
					t.Fatalf("reordered/duplicated frames must be tolerated by last-writer-wins: %+v chain=%+v", got, in.Chain.Reasons)
				}

				// Matching observations on both sides are not enough if the cursor was fabricated.
				forged := "dup-" + dup.SSEID
				o.Frames[len(o.Frames)-1].SSEID = forged
				in.Connection.Client[len(in.Connection.Client)-1].SSEID = forged
				in.Chain = reconcile()
				if in.Chain.Verdict != recovery.VerdictAmbiguous || recovery.VerifyBoundary(in).Verdict == recovery.BoundaryVerified {
					t.Fatalf("a fabricated journal cursor must not earn recovery credit: %+v", in.Chain)
				}
			})
		})
	}
}

func TestPostgreSQL_RecoveryBoundaryDetectsPaginationSkipUnderPreBindDelete(t *testing.T) {
	// Scenario: delete a pre-bind record between two baseline pages. The next record shifts
	// into the already-read page, is never read, never changes, and so can never be restored.
	rt2 := newDeliveryRuntime(t, false)
	for i := 0; i < 12; i++ {
		rt2.create(rt2.tenantA, fmt.Sprintf("p-%d", i))
	}
	conn := rt2.open("")
	base := map[string]recovery.RecordVersion{}
	rt2.baselinePage(1, 5, base)
	var fromPage1 string
	for id := range base {
		fromPage1 = id
		break
	}
	rt2.remove(fromPage1) // a record of the already-read page 1 shifts the next record into that range
	for page := 2; rt2.baselinePage(page, 5, base) == 5; page++ {
	}
	time.Sleep(300 * time.Millisecond)
	conn.close()
	bundle := rt2.bundle(conn)
	chain := rt2.chain(bundle)
	rep := recovery.VerifyBoundary(recovery.BoundaryInput{
		Connection: bundle, Chain: recovery.ReconcileChain(chain), Journal: chain.Journal,
		BaselineAfterBind: true, Baseline: base, Final: rt2.finalState(), AuthorizedAtEnd: rt2.authorizedAtEnd(),
	})
	if rep.Verdict == recovery.BoundaryVerified || len(rep.Diffs) == 0 {
		t.Fatalf("a paginated baseline that skipped a surviving record was credited: %+v", rep)
	}
}

func TestPostgreSQL_RecoveryBoundaryRevocationAndTokenRotationWithdrawCredit(t *testing.T) {
	for _, mode := range []string{"membership revoked", "credential rotated"} {
		t.Run(mode, func(t *testing.T) {
			rt := newDeliveryRuntime(t, false)
			for i := 0; i < 6; i++ {
				rt.create(rt.tenantA, fmt.Sprintf("pre-%d", i))
			}
			conn := rt.open("")
			base := rt.baseline(5)
			rt.create(rt.tenantA, "before-revoke")
			rt.waitFrames(conn, 2)
			var afterID string

			switch mode {
			case "membership revoked":
				if err := rt.app.RemoveTenantMember(rt.tenantA, rt.userA); err != nil {
					t.Fatal(err)
				}
			default:
				u, _ := rt.app.FindRecordById("users", rt.userA)
				u.SetPassword("Rotated-Password-123!") // rotates the token key
				if err := rt.app.Save(u); err != nil {
					t.Fatal(err)
				}
			}
			time.Sleep(200 * time.Millisecond)
			framesAtRevoke := len(conn.client())
			afterID = rt.create(rt.tenantA, "after-revoke") // must not reach the revoked/rotated session
			time.Sleep(400 * time.Millisecond)
			conn.close()
			if got := len(conn.client()); got != framesAtRevoke {
				t.Fatalf("a revoked session received %d frame(s) after revocation", got-framesAtRevoke)
			}
			bundle := rt.bundle(conn)
			chain := rt.chain(bundle)
			chain.Authorize = func(row recovery.JournalRow) recovery.Authz { // rows after revocation are not owed
				a := rt.authorize(row)
				if row.RecordID == afterID {
					a.Allowed = false
				}
				return a
			}
			rep := recovery.VerifyBoundary(recovery.BoundaryInput{
				Connection: bundle, Chain: recovery.ReconcileChain(chain), Journal: chain.Journal,
				BaselineAfterBind: true, Baseline: base, Final: rt.finalState(), AuthorizedAtEnd: rt.authorizedAtEnd(),
			})
			if rep.Verdict == recovery.BoundaryVerified {
				t.Fatalf("recovery credited after %s: %+v", mode, rep)
			}
		})
	}
}

var _ = fmt.Sprint
