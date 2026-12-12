// Package verifier implements:
//  1. RLS-aware independent data & security integrity reconciliation (Phase 5),
//  2. Pilot capacity calibration & SLO baseline derivation using post-GC live heap (Phase 6),
//  3. Final 168-hour qualification reconciliation & immutable SHA-256 manifest verification (Phase 11),
//  4. Strictly read-only A11 Independent Operational Certification Audit (Section 14).
package verifier

import (
	"bufio"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/AbdullahZaher/ruxbase/bench/soak/internal/journeys"
	"github.com/AbdullahZaher/ruxbase/bench/soak/internal/state"
	"github.com/AbdullahZaher/ruxbase/bench/soak/internal/telemetry"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

const VerifierVersion = "w11-05-verifier-v2.2.0"

// ReconciliationTimeoutForCount computes a justified, bounded final reconciliation timeout
// based on durable ledger entry count (scaling above the fixed 30s limit for 7-day ledgers).
func ReconciliationTimeoutForCount(ledgerEntries int64) time.Duration {
	if ledgerEntries <= 0 {
		return 2 * time.Minute
	}
	budget := 2*time.Minute + time.Duration(ledgerEntries)*2*time.Millisecond
	if budget > 30*time.Minute {
		return 30 * time.Minute
	}
	return budget
}

// CheckOptions configures an independent integrity check pass.
type CheckOptions struct {
	Client                  *http.Client
	BaseURL                 string
	SuperToken              string
	Fixtures                *journeys.Fixtures // optional: enables live HTTP & strict-RLS SQL tenant verification
	Pool                    *pgxpool.Pool
	EvidenceDir             string
	CampaignID              string
	FullReconcile           bool          // when true, checks 100% of ledger entities instead of bounded recent window
	MaxRevalidationAttempts int           // bounded revalidation rounds for concurrent mutations/in-flight ops (default 5)
	RevalidationDelay       time.Duration // delay between revalidation rounds (default 150ms when hook is nil)
	QueryBatchSize          int           // SQL WHERE id = ANY($1) batch size (default 1000)

	// Deterministic synchronization hooks for integration testing (nil in production).
	BeforeSQLVerifyHook  func(round int)
	BeforeHTTPVerifyHook func(entityID string)

	// Optional internal query seams for deterministic unit tests (nil in production; defaults to opts.Pool SQL queries).
	queryByIDsFn   func(ctx context.Context, ids []string) (map[string]soakDBRow, error)
	queryByOpIDsFn func(ctx context.Context, opIDs []string) (map[string]soakDBRow, error)
}

// ReconstructedEntity represents the reconstructed lifecycle of one synthetic record from ledger.jsonl.
type ReconstructedEntity struct {
	EntityID        string `json:"entityId"`
	TenantID        string `json:"tenantId"`
	OpID            string `json:"opId"`
	LastSeq         int64  `json:"lastSeq,omitempty"`
	ExpectedPresent bool   `json:"expectedPresent"`
	Deleted         bool   `json:"deleted"`
	ExpectedText    string `json:"expectedText,omitempty"`
	ExpectedHash    string `json:"expectedHash,omitempty"`
	InFlight        bool   `json:"inFlight,omitempty"`
	InFlightKind    string `json:"inFlightKind,omitempty"`
}

// LedgerReconstruction summarizes reconstructed committed, deleted, and in-flight operations.
type LedgerReconstruction struct {
	TotalEntries       int
	MaxSeq             int64
	OrderedEntities    []*ReconstructedEntity
	ByEntity           map[string]*ReconstructedEntity
	ByOpID             map[string]*ReconstructedEntity
	PendingByOpID      map[string]state.LedgerEntry
	AckedByOpID        map[string]state.LedgerEntry
	AmbiguousByEntity  map[string][]state.LedgerEntry
	AmbiguousCreateOps []state.LedgerEntry
	InFlightCreateOps  []state.LedgerEntry
	Malformations      []string
	UnackedIntents     int
	CommittedCreates   int
	CommittedUpdates   int
	CommittedDeletes   int
	RejectedMutations  int
}

// IntegrityCheckReport captures one independent reconciliation pass with explicit
// failure attribution (never conflating RLS visibility/permissions/errors with missing data).
type IntegrityCheckReport struct {
	TimestampUTC                string   `json:"timestampUtc"`
	CampaignID                  string   `json:"campaignId,omitempty"`
	FullReconcile               bool     `json:"fullReconcile,omitempty"`
	StatusLabel                 string   `json:"statusLabel,omitempty"` // PASSED, FAILED, INTEGRITY_VERIFICATION_INCOMPLETE
	Passed                      bool     `json:"passed"`
	VerificationIncomplete      bool     `json:"verificationIncomplete"`
	DatabaseName                string   `json:"databaseName,omitempty"`
	SQLRole                     string   `json:"sqlRole,omitempty"`
	RoleSuperuser               bool     `json:"roleSuperuser"`
	RoleBypassRLS               bool     `json:"roleBypassRls"`
	TableOwner                  string   `json:"tableOwner,omitempty"`
	RLSEnabled                  bool     `json:"rlsEnabled"`
	DirectSQLVisibility         string   `json:"directSqlVisibility"` // OWNER_VISIBLE, HIDDEN_BY_RLS, NO_SELECT_PRIVILEGE, UNAVAILABLE
	RuntimeRoleRestricted       bool     `json:"runtimeRoleRestricted"`
	ReleaseBlockersPassed       bool     `json:"releaseBlockersPassed"`
	WorkerCampaignMatch         bool     `json:"workerCampaignMatch"`
	InitialSnapshotSeq          int64    `json:"initialSnapshotSeq,omitempty"`
	LedgerSnapshotSeq           int64    `json:"ledgerSnapshotSeq,omitempty"`
	ScopedPendingCreates        int      `json:"scopedPendingCreates,omitempty"`
	PostSnapshotCreatesObserved int      `json:"postSnapshotCreatesObserved,omitempty"`
	AmbiguousOutcomesResolved   int      `json:"ambiguousOutcomesResolved,omitempty"`
	BatchCount                  int      `json:"batchCount,omitempty"`
	LedgerChecked               int      `json:"ledgerChecked"`
	PhysicallyPresent           int      `json:"physicallyPresent"`
	IntentionallyDeleted        int      `json:"intentionallyDeleted"`
	ConcurrentTransitions       int      `json:"concurrentTransitionsResolved,omitempty"`
	UnresolvedInFlightRows      int      `json:"unresolvedInFlightRows,omitempty"`
	RevalidationAttemptsUsed    int      `json:"revalidationAttemptsUsed,omitempty"`
	RevalidationBudgetExhausted bool     `json:"revalidationBudgetExhausted,omitempty"`
	ConfirmedMissingRows        int      `json:"confirmedMissingRows"`
	ConfirmedMissingEntityIDs   []string `json:"confirmedMissingEntityIds,omitempty"` // bounded diagnostic sample, never used to grant credit
	ConfirmedResurrected        int      `json:"confirmedResurrectedRows"`
	CorruptedChecksumRows       int      `json:"corruptedChecksumRows"`
	HiddenByRLS                 int      `json:"hiddenByRls"`
	PermissionErrors            int      `json:"permissionErrors"`
	ConnectionErrors            int      `json:"connectionErrors"`
	QueryErrors                 int      `json:"queryErrors"`
	LedgerInconsistencies       int      `json:"ledgerInconsistencies"`
	InFlightIntents             int      `json:"inFlightIntents"`
	HTTPVerifiedRows            int      `json:"httpVerifiedRows"`
	HTTPCrossTenantDenied       int      `json:"httpCrossTenantDenied"`
	HTTPFailures                int      `json:"httpFailures"`
	RLSSQLVerifiedRows          int      `json:"rlsSqlVerifiedRows"`
	RLSSQLDeniedChecks          int      `json:"rlsSqlDeniedChecks"`
	NullTenantRows              int64    `json:"nullTenantRows"`
	TamperedRows                int64    `json:"tamperedRows"`
	DeadJobs                    int64    `json:"deadJobs"`
	FailedOutbox                int64    `json:"failedOutbox"`
	Failures                    []string `json:"failures,omitempty"`
}

// isAmbiguousNonCommitAck reports whether a non-committed ack represents an ambiguous
// client-side timeout/transport outcome where the server commit state is uncertain,
// as opposed to an explicit server HTTP rejection (4xx/5xx).
func isAmbiguousNonCommitAck(e state.LedgerEntry) bool {
	if e.Committed != nil && *e.Committed {
		return false
	}
	return e.HTTPStatus == 0 && e.Error != ""
}

// ReconstructExpectedLedger replays intent, ack, and legacy ledger entries into canonical
// per-entity expected state.
func ReconstructExpectedLedger(entries []state.LedgerEntry) LedgerReconstruction {
	var out LedgerReconstruction
	out.TotalEntries = len(entries)

	byEntity := make(map[string]*ReconstructedEntity)
	byOpID := make(map[string]*ReconstructedEntity)
	ackedByOpID := make(map[string]state.LedgerEntry)
	ambiguousByEntity := make(map[string][]state.LedgerEntry)
	entityPendingOps := make(map[string]map[string]string) // entityID -> opID -> kind
	var order []string
	var pendingOrder []string
	pendingIntents := make(map[string]state.LedgerEntry) // opId -> intent

	ensureEntity := func(id string) *ReconstructedEntity {
		ent, ok := byEntity[id]
		if !ok {
			ent = &ReconstructedEntity{EntityID: id}
			byEntity[id] = ent
			order = append(order, id)
		}
		return ent
	}

	clearEntityPendingOp := func(entityID, opID string, seq int64) {
		if entityID == "" {
			return
		}
		if ops := entityPendingOps[entityID]; ops != nil {
			delete(ops, opID)
			if len(ops) == 0 {
				delete(entityPendingOps, entityID)
			}
		}
		if ent, ok := byEntity[entityID]; ok {
			if ops := entityPendingOps[entityID]; len(ops) == 0 {
				ent.InFlight = false
				ent.InFlightKind = ""
			} else {
				ent.InFlight = true
				for _, k := range ops {
					ent.InFlightKind = k
					break
				}
			}
			ent.LastSeq = seq
		}
	}

	for idx, e := range entries {
		if e.Seq > out.MaxSeq {
			out.MaxSeq = e.Seq
		}
		if e.OpID == "" || e.Kind == "" || e.TenantID == "" {
			out.Malformations = append(out.Malformations, fmt.Sprintf("ledger entry %d missing opId/kind/tenantId", idx+1))
			continue
		}

		switch e.Phase {
		case "intent":
			if _, exists := pendingIntents[e.OpID]; !exists {
				pendingOrder = append(pendingOrder, e.OpID)
			}
			pendingIntents[e.OpID] = e
			if e.EntityID != "" {
				ent := ensureEntity(e.EntityID)
				if entityPendingOps[e.EntityID] == nil {
					entityPendingOps[e.EntityID] = make(map[string]string)
				}
				entityPendingOps[e.EntityID][e.OpID] = e.Kind
				ent.InFlight = true
				ent.InFlightKind = e.Kind
				ent.LastSeq = e.Seq
			}
		case "ack":
			delete(pendingIntents, e.OpID)
			ackedByOpID[e.OpID] = e
			committed := e.Committed != nil && *e.Committed
			if !committed {
				out.RejectedMutations++
				clearEntityPendingOp(e.EntityID, e.OpID, e.Seq)
				if isAmbiguousNonCommitAck(e) {
					if e.EntityID != "" {
						ambiguousByEntity[e.EntityID] = append(ambiguousByEntity[e.EntityID], e)
					} else if e.Kind == "record_create" {
						out.AmbiguousCreateOps = append(out.AmbiguousCreateOps, e)
					}
				}
				continue
			}
			if e.EntityID == "" {
				out.Malformations = append(out.Malformations, fmt.Sprintf("committed ack %s missing entityId", e.OpID))
				continue
			}
			ent := ensureEntity(e.EntityID)
			clearEntityPendingOp(e.EntityID, e.OpID, e.Seq)
			delete(ambiguousByEntity, e.EntityID)
			ent.TenantID = e.TenantID
			ent.OpID = e.OpID
			ent.LastSeq = e.Seq
			byOpID[e.OpID] = ent
			switch e.Kind {
			case "record_create":
				out.CommittedCreates++
				ent.ExpectedPresent = true
				ent.Deleted = false
				ent.ExpectedText = e.ExpectedText
				ent.ExpectedHash = e.ExpectedHash
			case "record_update":
				out.CommittedUpdates++
				ent.ExpectedPresent = true
				ent.Deleted = false
				ent.ExpectedText = e.ExpectedText
				ent.ExpectedHash = e.ExpectedHash
			case "record_delete":
				out.CommittedDeletes++
				ent.ExpectedPresent = false
				ent.Deleted = true
			default:
				out.Malformations = append(out.Malformations, fmt.Sprintf("unknown ledger kind %q on op %s", e.Kind, e.OpID))
			}
		case "":
			// Legacy single-entry format
			if e.EntityID == "" {
				out.Malformations = append(out.Malformations, fmt.Sprintf("legacy ledger entry %s missing entityId", e.OpID))
				continue
			}
			ent := ensureEntity(e.EntityID)
			ent.TenantID = e.TenantID
			ent.OpID = e.OpID
			ent.LastSeq = e.Seq
			byOpID[e.OpID] = ent
			if e.Kind == "record_delete" || e.Deleted {
				out.CommittedDeletes++
				ent.ExpectedPresent = false
				ent.Deleted = true
			} else if e.Kind == "record_create" || e.Kind == "record_update" {
				if e.Kind == "record_create" {
					out.CommittedCreates++
				} else {
					out.CommittedUpdates++
				}
				ent.ExpectedPresent = true
				ent.Deleted = false
				ent.ExpectedText = e.ExpectedText
				ent.ExpectedHash = e.ExpectedHash
			}
		default:
			out.Malformations = append(out.Malformations, fmt.Sprintf("unknown ledger phase %q on op %s", e.Phase, e.OpID))
		}
	}

	out.UnackedIntents = len(pendingIntents)
	out.PendingByOpID = pendingIntents
	out.AckedByOpID = ackedByOpID
	out.AmbiguousByEntity = ambiguousByEntity
	for _, opID := range pendingOrder {
		intent, ok := pendingIntents[opID]
		if !ok {
			continue
		}
		if intent.Kind == "record_create" && intent.EntityID == "" {
			out.InFlightCreateOps = append(out.InFlightCreateOps, intent)
		}
	}

	out.ByEntity = byEntity
	out.ByOpID = byOpID
	out.OrderedEntities = make([]*ReconstructedEntity, 0, len(order))
	for _, id := range order {
		out.OrderedEntities = append(out.OrderedEntities, byEntity[id])
	}
	return out
}

// RunIntegrityCheck executes an independent, fail-closed integrity reconciliation.
// It distinguishes missing records from RLS visibility restrictions, permission denials,
// query errors, and connection failures, and validates canonical content checksums.
func RunIntegrityCheck(ctx context.Context, opts CheckOptions) IntegrityCheckReport {
	rep := IntegrityCheckReport{
		TimestampUTC:        time.Now().UTC().Format(time.RFC3339),
		CampaignID:          opts.CampaignID,
		Passed:              true,
		DirectSQLVisibility: "UNAVAILABLE",
	}

	failIncomplete := func(msg string) {
		rep.Passed = false
		rep.VerificationIncomplete = true
		rep.Failures = append(rep.Failures, msg)
	}
	failCritical := func(msg string) {
		rep.Passed = false
		rep.Failures = append(rep.Failures, msg)
	}

	if opts.Pool == nil {
		failIncomplete("mandatory PostgreSQL verification pool is nil")
	}
	if opts.Client == nil || opts.BaseURL == "" || opts.SuperToken == "" {
		failIncomplete("mandatory Ruxbase HTTP verification client/baseURL/superToken is missing")
	}

	// 0. Validate worker heartbeat campaign binding when evidence directory & campaign ID exist
	if opts.EvidenceDir != "" && opts.CampaignID != "" {
		hbPath := filepath.Join(opts.EvidenceDir, "worker-heartbeat.json")
		if hbRaw, err := os.ReadFile(hbPath); err == nil {
			var hb state.WorkerHeartbeat
			if uErr := json.Unmarshal(hbRaw, &hb); uErr != nil {
				failCritical(fmt.Sprintf("corrupt worker-heartbeat.json: %v", uErr))
			} else if hb.CampaignID != opts.CampaignID {
				failCritical(fmt.Sprintf("campaign ID mismatch on soak-worker: heartbeat=%q active=%q", hb.CampaignID, opts.CampaignID))
			} else {
				rep.WorkerCampaignMatch = true
			}
		} else if !os.IsNotExist(err) {
			failIncomplete(fmt.Sprintf("unable to read worker-heartbeat.json: %v", err))
		}
	}

	var hasDirectVisibility bool
	var canSetRLSRole bool

	if opts.Pool != nil {
		// 1. Inspect database identity, role privileges, and ruxbase_app restrictions
		var appSuper, appBypass bool
		if err := opts.Pool.QueryRow(ctx, "SELECT rolsuper, rolbypassrls FROM pg_roles WHERE rolname = 'ruxbase_app'").Scan(&appSuper, &appBypass); err != nil {
			classifySQLError(&rep, "verify ruxbase_app role", err)
		} else if appSuper || appBypass {
			failCritical(fmt.Sprintf("SECURITY VIOLATION: ruxbase_app super=%v bypassrls=%v", appSuper, appBypass))
		} else {
			rep.RuntimeRoleRestricted = true
		}

		if err := opts.Pool.QueryRow(ctx, `
			SELECT current_database(), current_user, r.rolsuper, r.rolbypassrls,
			       pg_has_role(current_user, 'ruxbase_api', 'MEMBER')
			FROM pg_roles r WHERE r.rolname = current_user
		`).Scan(&rep.DatabaseName, &rep.SQLRole, &rep.RoleSuperuser, &rep.RoleBypassRLS, &canSetRLSRole); err != nil {
			classifySQLError(&rep, "inspect verifier SQL role", err)
		}

		// 2. Inspect RLS & ownership visibility on soak_items BEFORE running any data queries
		var forceRLS, hasSelect bool
		err := opts.Pool.QueryRow(ctx, `
			SELECT c.relrowsecurity, c.relforcerowsecurity,
			       pg_get_userbyid(c.relowner),
			       has_table_privilege(current_user, c.oid, 'SELECT')
			FROM pg_class c
			JOIN pg_namespace n ON n.oid = c.relnamespace
			WHERE n.nspname = 'public' AND c.relname = $1
		`, journeys.SoakItemsCollection).Scan(&rep.RLSEnabled, &forceRLS, &rep.TableOwner, &hasSelect)
		if err != nil {
			classifySQLError(&rep, "inspect soak_items pg_class", err)
		} else {
			if !rep.RLSEnabled {
				failCritical(fmt.Sprintf("relrowsecurity is FALSE on %s", journeys.SoakItemsCollection))
			}
			switch {
			case !hasSelect:
				rep.DirectSQLVisibility = "NO_SELECT_PRIVILEGE"
			case !rep.RLSEnabled || rep.RoleSuperuser || rep.RoleBypassRLS || (rep.SQLRole == rep.TableOwner && !forceRLS):
				rep.DirectSQLVisibility = "OWNER_VISIBLE"
				hasDirectVisibility = true
			default:
				rep.DirectSQLVisibility = "HIDDEN_BY_RLS"
			}
		}

		// 3. Check system tables without RLS (_jobs, _outbox_events)
		if err := opts.Pool.QueryRow(ctx, "SELECT count(*) FROM _jobs WHERE status = 'dead'").Scan(&rep.DeadJobs); err != nil {
			classifySQLError(&rep, "query _jobs dead count", err)
		}
		if err := opts.Pool.QueryRow(ctx, "SELECT count(*) FROM _outbox_events WHERE status = 'failed'").Scan(&rep.FailedOutbox); err != nil {
			classifySQLError(&rep, "query _outbox_events failed count", err)
		}
		if rep.FailedOutbox > 0 {
			failCritical(fmt.Sprintf("found %d failed outbox events", rep.FailedOutbox))
		}

		// 4. Null-tenant & forged-row checks ONLY when visibility is actually proven
		if hasDirectVisibility {
			if err := opts.Pool.QueryRow(ctx, "SELECT count(*) FROM soak_items WHERE tenant_id IS NULL OR tenant_id = ''").Scan(&rep.NullTenantRows); err != nil {
				classifySQLError(&rep, "query null tenant rows", err)
			} else if rep.NullTenantRows > 0 {
				failCritical(fmt.Sprintf("found %d soak_items rows with null/empty tenant_id", rep.NullTenantRows))
			}

			if err := opts.Pool.QueryRow(ctx, "SELECT count(*) FROM soak_items WHERE title = 'FORGED_CROSS_TENANT_SOAK'").Scan(&rep.TamperedRows); err != nil {
				classifySQLError(&rep, "query forged cross-tenant rows", err)
			} else if rep.TamperedRows > 0 {
				failCritical(fmt.Sprintf("found %d forged cross-tenant rows in soak_items", rep.TamperedRows))
			}
		} else if rep.DirectSQLVisibility != "UNAVAILABLE" {
			failIncomplete(fmt.Sprintf("SQL connection role %q has %s on RLS-protected %s (cannot perform unmasked physical reconciliation; use non-superuser table owner ruxbase_app for verifier DB)", rep.SQLRole, rep.DirectSQLVisibility, journeys.SoakItemsCollection))
		}

		// 5. Reconstruct expected mutation lifecycles from durable ledger.jsonl
		entries, err := state.ReadLedger(opts.EvidenceDir)
		if err != nil {
			rep.LedgerInconsistencies++
			failIncomplete(fmt.Sprintf("failed reading ledger.jsonl: %v", err))
		} else if len(entries) > 0 {
			rec := ReconstructExpectedLedger(entries)
			rep.LedgerSnapshotSeq = rec.MaxSeq
			if len(rec.Malformations) > 0 {
				rep.LedgerInconsistencies += len(rec.Malformations)
				failCritical(fmt.Sprintf("ledger contains %d malformed entry/entries (first: %s)", len(rec.Malformations), rec.Malformations[0]))
			}
			rep.InFlightIntents = rec.UnackedIntents

			targets := rec.OrderedEntities
			if !opts.FullReconcile && len(targets) > 250 {
				targets = targets[len(targets)-250:]
			}

			if !hasDirectVisibility {
				for _, ent := range targets {
					if ent.InFlight {
						rep.UnresolvedInFlightRows++
						continue
					}
					rep.LedgerChecked++
					if rep.DirectSQLVisibility == "NO_SELECT_PRIVILEGE" {
						rep.PermissionErrors++
					} else {
						rep.HiddenByRLS++
					}
				}
			} else {
				activeSamples := reconcileWithConsistency(ctx, opts, &rep, targets, rec, failCritical, failIncomplete)

				// 6. Independent RLS-aware tenant verification (HTTP REST + Strict-RLS SQL role)
				if opts.Fixtures != nil && opts.Client != nil && opts.BaseURL != "" {
					verifyRLSAccessSamples(ctx, opts, activeSamples, canSetRLSRole, &rep, failCritical, failIncomplete)
				}
			}
		}
	}

	// 7. Verify /api/studio/overview CheckReleaseBlockers (migrations, non-superuser, storage SHA-256)
	if opts.Client != nil && opts.BaseURL != "" && opts.SuperToken != "" {
		st, raw, err := journeys.DoJSON(ctx, opts.Client, http.MethodGet, strings.TrimRight(opts.BaseURL, "/")+"/api/studio/overview", opts.SuperToken, nil)
		if err != nil || st != http.StatusOK {
			failIncomplete(fmt.Sprintf("GET /api/studio/overview failed: status=%d err=%v", st, err))
		} else {
			var ov struct {
				ReleaseBlockers struct {
					Passed   bool `json:"passed"`
					Findings []struct {
						Code    string `json:"code"`
						Detail  string `json:"detail"`
						Blocked bool   `json:"blocked"`
					} `json:"findings"`
				} `json:"releaseBlockers"`
			}
			if json.Unmarshal(raw, &ov) != nil {
				failIncomplete("failed parsing /api/studio/overview JSON")
			} else {
				rep.ReleaseBlockersPassed = ov.ReleaseBlockers.Passed
				if !ov.ReleaseBlockers.Passed {
					for _, f := range ov.ReleaseBlockers.Findings {
						if f.Blocked {
							failCritical(fmt.Sprintf("releaseBlocker[%s]: %s", f.Code, f.Detail))
						}
					}
				}
			}
		}
	}

	if rep.PermissionErrors > 0 || rep.ConnectionErrors > 0 || rep.QueryErrors > 0 || rep.HiddenByRLS > 0 || rep.UnresolvedInFlightRows > 0 {
		rep.VerificationIncomplete = true
		rep.Passed = false
	}

	rep.FullReconcile = opts.FullReconcile
	switch {
	case rep.Passed && !rep.VerificationIncomplete:
		rep.StatusLabel = "PASSED"
	case rep.VerificationIncomplete && rep.ConfirmedMissingRows == 0 && rep.CorruptedChecksumRows == 0 && rep.ConfirmedResurrected == 0 && rep.TamperedRows == 0 && rep.NullTenantRows == 0 && rep.FailedOutbox == 0 && rep.HTTPFailures == 0 && rep.LedgerInconsistencies == 0:
		rep.StatusLabel = "INTEGRITY_VERIFICATION_INCOMPLETE"
	default:
		rep.StatusLabel = "FAILED"
	}

	return rep
}

type soakDBRow struct {
	ID       string
	TenantID string
	OpID     string
	Title    string
	Checksum string
}

func querySoakItemsBatch(ctx context.Context, pool *pgxpool.Pool, ids []string, batchSize int, rep *IntegrityCheckReport) (map[string]soakDBRow, error) {
	res := make(map[string]soakDBRow, len(ids))
	if len(ids) == 0 {
		return res, nil
	}
	if batchSize <= 0 {
		batchSize = 1000
	}
	for start := 0; start < len(ids); start += batchSize {
		end := min(start+batchSize, len(ids))
		chunk := ids[start:end]
		rep.BatchCount++
		rows, err := pool.Query(ctx, "SELECT id, tenant_id, op_id, title, checksum FROM soak_items WHERE id = ANY($1::text[])", chunk)
		if err != nil {
			classifySQLError(rep, fmt.Sprintf("batch query soak_items (%d ids)", len(chunk)), err)
			return res, err
		}
		for rows.Next() {
			var r soakDBRow
			if sErr := rows.Scan(&r.ID, &r.TenantID, &r.OpID, &r.Title, &r.Checksum); sErr != nil {
				rows.Close()
				classifySQLError(rep, "scan soak_items batch row", sErr)
				return res, sErr
			}
			res[r.ID] = r
		}
		if rErr := rows.Err(); rErr != nil {
			rows.Close()
			classifySQLError(rep, "iterate soak_items batch", rErr)
			return res, rErr
		}
		rows.Close()
	}
	return res, nil
}

func querySoakItemsByOpIDBatch(ctx context.Context, pool *pgxpool.Pool, opIDs []string, batchSize int, rep *IntegrityCheckReport) (map[string]soakDBRow, error) {
	res := make(map[string]soakDBRow, len(opIDs))
	if len(opIDs) == 0 || pool == nil {
		return res, nil
	}
	if batchSize <= 0 {
		batchSize = 1000
	}
	for start := 0; start < len(opIDs); start += batchSize {
		end := min(start+batchSize, len(opIDs))
		chunk := opIDs[start:end]
		rep.BatchCount++
		rows, err := pool.Query(ctx, "SELECT id, tenant_id, op_id, title, checksum FROM soak_items WHERE op_id = ANY($1::text[])", chunk)
		if err != nil {
			classifySQLError(rep, fmt.Sprintf("batch query soak_items by op_id (%d op_ids)", len(chunk)), err)
			return res, err
		}
		for rows.Next() {
			var r soakDBRow
			if sErr := rows.Scan(&r.ID, &r.TenantID, &r.OpID, &r.Title, &r.Checksum); sErr != nil {
				rows.Close()
				classifySQLError(rep, "scan soak_items by op_id batch row", sErr)
				return res, sErr
			}
			res[r.OpID] = r
		}
		if rErr := rows.Err(); rErr != nil {
			rows.Close()
			classifySQLError(rep, "iterate soak_items by op_id batch", rErr)
			return res, rErr
		}
		rows.Close()
	}
	return res, nil
}

func checkEntityAgainstDB(ent *ReconstructedEntity, row soakDBRow, exists bool) (matched bool, sameOpCorruption bool, conflict string) {
	if !ent.ExpectedPresent || ent.Deleted {
		if !exists {
			return true, false, ""
		}
		return false, false, "resurrected"
	}
	if !exists {
		return false, false, "missing"
	}
	expectedSum := ent.ExpectedHash
	if expectedSum == "" && ent.ExpectedText != "" && ent.OpID != "" {
		expectedSum = journeys.CanonicalRecordChecksum(ent.OpID, ent.ExpectedText)
	}
	actualComputed := expectedChecksumForRow(row.OpID, ent.EntityID, row.Title)
	valid := row.TenantID == ent.TenantID &&
		(ent.ExpectedText == "" || row.Title == ent.ExpectedText) &&
		(expectedSum == "" || row.Checksum == expectedSum) &&
		(row.Checksum == "" || row.Checksum == actualComputed || row.Checksum == sha256Hex(ent.EntityID+"|"+row.Title))
	if valid {
		return true, false, ""
	}
	if row.OpID == ent.OpID {
		return false, true, "same_op_corruption"
	}
	return false, false, "op_mismatch"
}

func checkEntityAgainstDBWithAmbiguous(ent *ReconstructedEntity, ambiguous []state.LedgerEntry, row soakDBRow, exists bool) (matched bool, resolvedEnt *ReconstructedEntity, ambiguousResolved bool, sameOpCorruption bool, conflict string) {
	matched, sameOpCorruption, conflict = checkEntityAgainstDB(ent, row, exists)
	if matched || len(ambiguous) == 0 {
		return matched, ent, false, sameOpCorruption, conflict
	}
	// Check only durable client-timeout/transport ambiguous acks (never explicit HTTP rejections).
	for i := len(ambiguous) - 1; i >= 0; i-- {
		amb := ambiguous[i]
		if !isAmbiguousNonCommitAck(amb) {
			continue
		}
		switch amb.Kind {
		case "record_delete":
			if !exists {
				cp := *ent
				cp.OpID = amb.OpID
				cp.ExpectedPresent = false
				cp.Deleted = true
				return true, &cp, true, false, ""
			}
		case "record_update":
			if exists && row.OpID == amb.OpID {
				expectedSum := amb.ExpectedHash
				if expectedSum == "" && amb.ExpectedText != "" && amb.OpID != "" {
					expectedSum = journeys.CanonicalRecordChecksum(amb.OpID, amb.ExpectedText)
				}
				actualComputed := expectedChecksumForRow(row.OpID, ent.EntityID, row.Title)
				valid := row.TenantID == amb.TenantID &&
					(amb.ExpectedText == "" || row.Title == amb.ExpectedText) &&
					(expectedSum == "" || row.Checksum == expectedSum) &&
					(row.Checksum == "" || row.Checksum == actualComputed || row.Checksum == sha256Hex(ent.EntityID+"|"+row.Title))
				if valid {
					cp := *ent
					cp.OpID = amb.OpID
					cp.ExpectedText = amb.ExpectedText
					cp.ExpectedHash = expectedSum
					return true, &cp, true, false, ""
				}
				return false, ent, false, true, "same_op_corruption"
			}
		}
	}
	return false, ent, false, sameOpCorruption, conflict
}

func reconcileWithConsistency(
	ctx context.Context,
	opts CheckOptions,
	rep *IntegrityCheckReport,
	targets []*ReconstructedEntity,
	rec LedgerReconstruction,
	failCritical func(string),
	failIncomplete func(string),
) []*ReconstructedEntity {
	if opts.BeforeSQLVerifyHook != nil {
		opts.BeforeSQLVerifyHook(0)
	}

	batchSize := opts.QueryBatchSize
	if batchSize <= 0 {
		batchSize = 1000
	}

	queryByIDs := opts.queryByIDsFn
	if queryByIDs == nil {
		queryByIDs = func(ctx context.Context, ids []string) (map[string]soakDBRow, error) {
			return querySoakItemsBatch(ctx, opts.Pool, ids, batchSize, rep)
		}
	}
	queryByOpIDs := opts.queryByOpIDsFn
	if queryByOpIDs == nil {
		queryByOpIDs = func(ctx context.Context, opIDs []string) (map[string]soakDBRow, error) {
			return querySoakItemsByOpIDBatch(ctx, opts.Pool, opIDs, batchSize, rep)
		}
	}

	// Freeze the explicit round-0 ledger high-water mark and scoped pending create identities.
	// Periodic live verification MUST revalidate the original scoped operations without
	// admitting brand-new post-snapshot operations into the running verification scope.
	initialHighWaterSeq := rec.MaxSeq
	rep.InitialSnapshotSeq = initialHighWaterSeq

	resolvedPresent := make(map[string]*ReconstructedEntity, len(targets))
	resolvedDeleted := make(map[string]bool)
	settledOrder := make([]string, 0, len(targets))
	settledOrderSet := make(map[string]bool, len(targets))
	suspectSet := make(map[string]bool)
	var suspects []string
	round0Seq := make(map[string]int64, len(targets))

	queryIDs := make([]string, 0, len(targets))
	for _, ent := range targets {
		if !settledOrderSet[ent.EntityID] {
			settledOrderSet[ent.EntityID] = true
			settledOrder = append(settledOrder, ent.EntityID)
		}
		round0Seq[ent.EntityID] = ent.LastSeq
		if ent.InFlight {
			if !suspectSet[ent.EntityID] {
				suspectSet[ent.EntityID] = true
				suspects = append(suspects, ent.EntityID)
			}
			continue
		}
		queryIDs = append(queryIDs, ent.EntityID)
	}

	dbRows, qErr := queryByIDs(ctx, queryIDs)
	if qErr != nil {
		return nil
	}

	recordLossOrCorruption := func(ent *ReconstructedEntity, row soakDBRow, exists bool, conflict string) {
		switch conflict {
		case "resurrected":
			rep.ConfirmedResurrected++
			failCritical(fmt.Sprintf("committed deleted row %s still exists in PostgreSQL", ent.EntityID))
		case "missing":
			rep.ConfirmedMissingRows++
			if len(rep.ConfirmedMissingEntityIDs) < 32 {
				rep.ConfirmedMissingEntityIDs = append(rep.ConfirmedMissingEntityIDs, ent.EntityID)
			}
		case "same_op_corruption", "op_mismatch":
			rep.CorruptedChecksumRows++
			expectedSum := ent.ExpectedHash
			if expectedSum == "" && ent.ExpectedText != "" && ent.OpID != "" {
				expectedSum = journeys.CanonicalRecordChecksum(ent.OpID, ent.ExpectedText)
			}
			failCritical(fmt.Sprintf("content/checksum/tenant mismatch on %s: db=(tenant=%s,op=%s,title=%q,chk=%s) expected=(tenant=%s,op=%s,title=%q,chk=%s)",
				ent.EntityID, row.TenantID, row.OpID, row.Title, row.Checksum, ent.TenantID, ent.OpID, ent.ExpectedText, expectedSum))
		}
	}

	verifyNonCommittedCreateOutcomes := func(entries []state.LedgerEntry) bool {
		if len(entries) == 0 {
			return true
		}
		opIDs := make([]string, 0, len(entries))
		for _, e := range entries {
			opIDs = append(opIDs, e.OpID)
		}
		byOp, err := queryByOpIDs(ctx, opIDs)
		if err != nil {
			return false
		}
		for _, ack := range entries {
			row, exists := byOp[ack.OpID]
			if !isAmbiguousNonCommitAck(ack) {
				// Explicit HTTP rejection (4xx/5xx): MUST NOT exist in PostgreSQL.
				if exists {
					rep.CorruptedChecksumRows++
					failCritical(fmt.Sprintf("explicitly rejected create op %s (status=%d) unexpectedly persisted as row %s", ack.OpID, ack.HTTPStatus, row.ID))
				}
				continue
			}
			// Ambiguous timeout/transport create: either rolled back (!exists) or committed cleanly with valid checksum/tenant.
			if !exists {
				rep.AmbiguousOutcomesResolved++
				continue
			}
			expectedSum := ack.ExpectedHash
			if expectedSum == "" && ack.ExpectedText != "" && ack.OpID != "" {
				expectedSum = journeys.CanonicalRecordChecksum(ack.OpID, ack.ExpectedText)
			}
			actualComputed := expectedChecksumForRow(row.OpID, row.ID, row.Title)
			valid := row.TenantID == ack.TenantID &&
				(ack.ExpectedText == "" || row.Title == ack.ExpectedText) &&
				(expectedSum == "" || row.Checksum == expectedSum) &&
				(row.Checksum == "" || row.Checksum == actualComputed || row.Checksum == sha256Hex(row.ID+"|"+row.Title))
			if !valid {
				rep.CorruptedChecksumRows++
				failCritical(fmt.Sprintf("ambiguous timed-out create op %s persisted with mismatched data on row %s: db=(tenant=%s,title=%q,chk=%s) expected=(tenant=%s,title=%q,chk=%s)",
					ack.OpID, row.ID, row.TenantID, row.Title, row.Checksum, ack.TenantID, ack.ExpectedText, expectedSum))
				continue
			}
			rep.AmbiguousOutcomesResolved++
		}
		return true
	}

	for _, ent := range targets {
		if ent.InFlight {
			continue
		}
		row, exists := dbRows[ent.EntityID]
		matched, resolvedEnt, ambResolved, sameOpCorruption, conflict := checkEntityAgainstDBWithAmbiguous(ent, rec.AmbiguousByEntity[ent.EntityID], row, exists)
		if matched {
			if ambResolved {
				rep.AmbiguousOutcomesResolved++
			}
			if !resolvedEnt.ExpectedPresent || resolvedEnt.Deleted || (ambResolved && !exists) {
				resolvedDeleted[ent.EntityID] = true
			} else {
				resolvedPresent[ent.EntityID] = resolvedEnt
			}
			continue
		}
		if sameOpCorruption {
			recordLossOrCorruption(ent, row, exists, conflict)
			continue
		}
		if !suspectSet[ent.EntityID] {
			suspectSet[ent.EntityID] = true
			suspects = append(suspects, ent.EntityID)
		}
	}

	// Verify any already-acked ambiguous creates in scope (for FullReconcile check all; for periodic check bounded recent window).
	if len(rec.AmbiguousCreateOps) > 0 {
		ambCreates := rec.AmbiguousCreateOps
		if !opts.FullReconcile && len(ambCreates) > 50 {
			ambCreates = ambCreates[len(ambCreates)-50:]
		}
		if !verifyNonCommittedCreateOutcomes(ambCreates) {
			return nil
		}
	}

	// Freeze ONLY the round-0 pending create op IDs into the active verification scope.
	scopedPendingCreates := make(map[string]state.LedgerEntry, len(rec.InFlightCreateOps))
	scopedPendingOrder := make([]string, 0, len(rec.InFlightCreateOps))
	for _, ic := range rec.InFlightCreateOps {
		if _, dup := scopedPendingCreates[ic.OpID]; !dup {
			scopedPendingCreates[ic.OpID] = ic
			scopedPendingOrder = append(scopedPendingOrder, ic.OpID)
		}
	}
	rep.ScopedPendingCreates = len(scopedPendingCreates)
	latestRec := rec

	if len(suspects) > 0 || len(scopedPendingCreates) > 0 {
		maxRounds := opts.MaxRevalidationAttempts
		if maxRounds <= 0 {
			if opts.BeforeSQLVerifyHook != nil {
				maxRounds = 5
			} else {
				maxRounds = 10
			}
		}
		delay := opts.RevalidationDelay
		if delay == 0 && opts.BeforeSQLVerifyHook == nil {
			delay = 200 * time.Millisecond
		}

		for round := 1; round <= maxRounds && (len(suspects) > 0 || len(scopedPendingCreates) > 0); round++ {
			rep.RevalidationAttemptsUsed = round
			if delay > 0 {
				select {
				case <-ctx.Done():
					classifySQLError(rep, "revalidation delay", ctx.Err())
					return nil
				case <-time.After(delay):
				}
			}
			if opts.BeforeSQLVerifyHook != nil {
				opts.BeforeSQLVerifyHook(round)
			}

			entries2, rErr := state.ReadLedger(opts.EvidenceDir)
			if rErr != nil {
				rep.LedgerInconsistencies++
				failIncomplete(fmt.Sprintf("failed re-reading ledger.jsonl during revalidation: %v", rErr))
				break
			}
			rec2 := ReconstructExpectedLedger(entries2)
			latestRec = rec2
			rep.LedgerSnapshotSeq = rec2.MaxSeq
			if len(rec2.Malformations) > 0 {
				rep.LedgerInconsistencies += len(rec2.Malformations)
				failCritical(fmt.Sprintf("ledger contains %d malformed entry/entries during revalidation", len(rec2.Malformations)))
				break
			}

			// Track newer post-snapshot in-flight creates strictly for observability;
			// they are covered by subsequent periodic checkpoints and final drained reconciliation.
			postSnapCreates := 0
			for _, ic := range rec2.InFlightCreateOps {
				if ic.Seq > initialHighWaterSeq {
					postSnapCreates++
				}
			}
			if postSnapCreates > rep.PostSnapshotCreatesObserved {
				rep.PostSnapshotCreatesObserved = postSnapCreates
			}

			// Evaluate ONLY the frozen initial scoped pending creates.
			nextScopedPending := make(map[string]state.LedgerEntry, len(scopedPendingCreates))
			nextScopedOrder := make([]string, 0, len(scopedPendingOrder))
			var settledNonCommitCreates []state.LedgerEntry
			for _, opID := range scopedPendingOrder {
				ic, ok := scopedPendingCreates[opID]
				if !ok {
					continue
				}
				if ent2, committed := rec2.ByOpID[opID]; committed {
					// Acknowledged create -> associate with resulting entity and verify against PostgreSQL.
					if !suspectSet[ent2.EntityID] {
						suspectSet[ent2.EntityID] = true
						suspects = append(suspects, ent2.EntityID)
					}
					if !settledOrderSet[ent2.EntityID] {
						settledOrderSet[ent2.EntityID] = true
						settledOrder = append(settledOrder, ent2.EntityID)
					}
					round0Seq[ent2.EntityID] = ent2.LastSeq
					continue
				}
				if ack, acked := rec2.AckedByOpID[opID]; acked {
					// Explicit failure or ambiguous timeout ack arrived for this scoped create.
					settledNonCommitCreates = append(settledNonCommitCreates, ack)
					continue
				}
				if _, stillPending := rec2.PendingByOpID[opID]; stillPending {
					nextScopedPending[opID] = ic
					nextScopedOrder = append(nextScopedOrder, opID)
					continue
				}
				// Intent vanished from append-only ledger without an ack -> critical ledger inconsistency.
				rep.LedgerInconsistencies++
				failCritical(fmt.Sprintf("scoped pending create op %s disappeared from ledger without acknowledgment", opID))
			}
			scopedPendingCreates = nextScopedPending
			scopedPendingOrder = nextScopedOrder

			if !verifyNonCommittedCreateOutcomes(settledNonCommitCreates) {
				return nil
			}

			// Re-query only non-in-flight suspects
			reQueryIDs := make([]string, 0, len(suspects))
			for _, id := range suspects {
				if ent2 := rec2.ByEntity[id]; ent2 != nil && !ent2.InFlight {
					reQueryIDs = append(reQueryIDs, id)
				}
			}
			dbRows2, rQErr := queryByIDs(ctx, reQueryIDs)
			if rQErr != nil {
				return nil
			}

			nextSuspects := make([]string, 0, len(suspects))
			nextSuspectSet := make(map[string]bool)
			for _, id := range suspects {
				ent2 := rec2.ByEntity[id]
				if ent2 == nil || ent2.InFlight {
					nextSuspects = append(nextSuspects, id)
					nextSuspectSet[id] = true
					continue
				}
				row2, exists2 := dbRows2[id]
				matched, resolvedEnt2, ambResolved, sameOpCorruption, conflict := checkEntityAgainstDBWithAmbiguous(ent2, rec2.AmbiguousByEntity[id], row2, exists2)
				if matched {
					if ambResolved {
						rep.AmbiguousOutcomesResolved++
					}
					if !resolvedEnt2.ExpectedPresent || resolvedEnt2.Deleted || (ambResolved && !exists2) {
						resolvedDeleted[id] = true
					} else {
						resolvedPresent[id] = resolvedEnt2
					}
					rep.ConcurrentTransitions++
					continue
				}
				if sameOpCorruption {
					recordLossOrCorruption(ent2, row2, exists2, conflict)
					continue
				}
				if ent2.LastSeq != round0Seq[id] {
					// A newer concurrent mutation landed while querying; keep revalidating within budget
					round0Seq[id] = ent2.LastSeq
					nextSuspects = append(nextSuspects, id)
					nextSuspectSet[id] = true
					continue
				}
				// Ledger for this entity remained completely unchanged across refresh, yet DB disagrees.
				recordLossOrCorruption(ent2, row2, exists2, conflict)
			}
			suspects = nextSuspects
			suspectSet = nextSuspectSet
		}

		// Evaluate any remaining scoped suspects/in-flight creates after revalidation budget is exhausted
		if len(suspects) > 0 || len(scopedPendingCreates) > 0 {
			for _, id := range suspects {
				ent := latestRec.ByEntity[id]
				if ent != nil && !ent.InFlight {
					// Concurrent churn consumed all rounds without settling; mark unresolved incomplete
					rep.UnresolvedInFlightRows++
					continue
				}
				rep.UnresolvedInFlightRows++
			}
			rep.UnresolvedInFlightRows += len(scopedPendingCreates)
			if rep.UnresolvedInFlightRows > 0 {
				rep.RevalidationBudgetExhausted = true
				failIncomplete(fmt.Sprintf("INTEGRITY_VERIFICATION_INCOMPLETE: %d unresolved or concurrent in-flight operation(s) after revalidation budget", rep.UnresolvedInFlightRows))
			}
		}
	}

	// Final drained FullReconcile MUST have zero remaining unacked intents of ANY kind
	// (creates, updates, or deletes) anywhere in the complete ledger.
	if opts.FullReconcile {
		countedEntities := make(map[string]bool, len(suspects))
		for _, id := range suspects {
			countedEntities[id] = true
		}
		extraUnacked := 0
		for opID, pending := range latestRec.PendingByOpID {
			if _, alreadyCounted := scopedPendingCreates[opID]; alreadyCounted {
				continue
			}
			if pending.EntityID != "" && countedEntities[pending.EntityID] {
				continue
			}
			extraUnacked++
		}
		if extraUnacked > 0 {
			rep.UnresolvedInFlightRows += extraUnacked
			rep.RevalidationBudgetExhausted = true
			failIncomplete(fmt.Sprintf("INTEGRITY_VERIFICATION_INCOMPLETE: %d unacked post-snapshot operation(s) detected during drained full reconciliation", extraUnacked))
		}
	}

	if rep.ConfirmedMissingRows > 0 {
		failCritical(fmt.Sprintf("%d committed ledger row(s) confirmed missing from PostgreSQL", rep.ConfirmedMissingRows))
	}

	rep.PhysicallyPresent = len(resolvedPresent)
	rep.IntentionallyDeleted = len(resolvedDeleted)
	rep.LedgerChecked = rep.PhysicallyPresent + rep.IntentionallyDeleted + rep.ConfirmedMissingRows + rep.ConfirmedResurrected + rep.CorruptedChecksumRows + rep.UnresolvedInFlightRows

	activeSamples := make([]*ReconstructedEntity, 0, 10)
	for _, id := range settledOrder {
		if ent, ok := resolvedPresent[id]; ok {
			activeSamples = append(activeSamples, ent)
			if len(activeSamples) >= 10 {
				break
			}
		}
	}
	return activeSamples
}

func verifyRLSAccessSamples(
	ctx context.Context,
	opts CheckOptions,
	samples []*ReconstructedEntity,
	canSetRLSRole bool,
	rep *IntegrityCheckReport,
	failCritical func(string),
	failIncomplete func(string),
) {
	baseURL := strings.TrimRight(opts.BaseURL, "/")
	for _, ent := range samples {
		owner, ok := opts.Fixtures.UserForTenant(ent.TenantID)
		if !ok {
			continue
		}
		if opts.BeforeHTTPVerifyHook != nil {
			opts.BeforeHTTPVerifyHook(ent.EntityID)
		}
		// 6a. Authorized tenant HTTP GET must succeed and match checksum (with bounded ledger re-check on concurrent write)
		st, raw, err := journeys.DoJSON(ctx, opts.Client, http.MethodGet, baseURL+"/api/collections/"+journeys.SoakItemsCollection+"/records/"+ent.EntityID, owner.Token, nil)
		if err != nil || (st != http.StatusOK && st != http.StatusNotFound) {
			rep.HTTPFailures++
			failCritical(fmt.Sprintf("authorized tenant HTTP GET %s failed: status=%d err=%v", ent.EntityID, st, err))
			continue
		}
		var rec struct {
			ID       string `json:"id"`
			TenantID string `json:"tenant_id"`
			OpID     string `json:"op_id"`
			Checksum string `json:"checksum"`
		}
		if st == http.StatusOK {
			_ = json.Unmarshal(raw, &rec)
		}
		mismatch := st == http.StatusNotFound || rec.ID == "" || rec.TenantID != ent.TenantID || (ent.ExpectedHash != "" && rec.Checksum != ent.ExpectedHash)
		if mismatch && opts.EvidenceDir != "" {
			if entries2, rErr := state.ReadLedger(opts.EvidenceDir); rErr == nil {
				rec2 := ReconstructExpectedLedger(entries2)
				if ent2, exists := rec2.ByEntity[ent.EntityID]; exists {
					if ent2.InFlight {
						rep.UnresolvedInFlightRows++
						failIncomplete(fmt.Sprintf("INTEGRITY_VERIFICATION_INCOMPLETE: entity %s mutated in-flight during HTTP verification", ent.EntityID))
						continue
					}
					if ent2.Deleted || !ent2.ExpectedPresent {
						if st == http.StatusNotFound {
							rep.ConcurrentTransitions++
							continue
						}
					} else if ent2.OpID != ent.OpID {
						ent = ent2
						mismatch = st != http.StatusOK || rec.TenantID != ent.TenantID || (ent.ExpectedHash != "" && rec.Checksum != ent.ExpectedHash)
						if mismatch {
							// Re-fetch once in case HTTP saw pre-ack or post-ack transition
							st2, raw2, err2 := journeys.DoJSON(ctx, opts.Client, http.MethodGet, baseURL+"/api/collections/"+journeys.SoakItemsCollection+"/records/"+ent.EntityID, owner.Token, nil)
							if err2 == nil && st2 == http.StatusOK && json.Unmarshal(raw2, &rec) == nil {
								mismatch = rec.TenantID != ent.TenantID || (ent.ExpectedHash != "" && rec.Checksum != ent.ExpectedHash)
							}
						}
						if !mismatch {
							rep.ConcurrentTransitions++
						}
					}
					// Also resolve durable client-timed-out ambiguous outcomes during HTTP verification.
					ambDeleted := false
					if mismatch && len(rec2.AmbiguousByEntity[ent.EntityID]) > 0 {
						for i := len(rec2.AmbiguousByEntity[ent.EntityID]) - 1; i >= 0; i-- {
							amb := rec2.AmbiguousByEntity[ent.EntityID][i]
							if !isAmbiguousNonCommitAck(amb) {
								continue
							}
							if amb.Kind == "record_delete" && st == http.StatusNotFound {
								mismatch = false
								ambDeleted = true
								rep.AmbiguousOutcomesResolved++
								break
							}
							if amb.Kind == "record_update" && st == http.StatusOK && rec.OpID == amb.OpID {
								expectedSum := amb.ExpectedHash
								if expectedSum == "" && amb.ExpectedText != "" && amb.OpID != "" {
									expectedSum = journeys.CanonicalRecordChecksum(amb.OpID, amb.ExpectedText)
								}
								if rec.TenantID == amb.TenantID && (expectedSum == "" || rec.Checksum == expectedSum) {
									mismatch = false
									rep.AmbiguousOutcomesResolved++
									break
								}
							}
						}
					}
					if ambDeleted {
						continue
					}
				}
			}
		}
		if mismatch {
			rep.HTTPFailures++
			failCritical(fmt.Sprintf("HTTP record checksum/tenant mismatch on %s (status=%d op=%q chk=%q wantOp=%q wantChk=%q)", ent.EntityID, st, rec.OpID, rec.Checksum, ent.OpID, ent.ExpectedHash))
			continue
		}
		rep.HTTPVerifiedRows++

		// 6b. Foreign tenant HTTP GET must return 404/403
		foreign, hasForeign := opts.Fixtures.ForeignUserForTenant(ent.TenantID)
		if hasForeign {
			fst, _, ferr := journeys.DoJSON(ctx, opts.Client, http.MethodGet, baseURL+"/api/collections/"+journeys.SoakItemsCollection+"/records/"+ent.EntityID, foreign.Token, nil)
			if ferr == nil && (fst == http.StatusNotFound || fst == http.StatusForbidden) {
				rep.HTTPCrossTenantDenied++
			} else {
				failCritical(fmt.Sprintf("CROSS-TENANT HTTP EXPOSURE on %s by %s: status=%d err=%v", ent.EntityID, foreign.TenantID, fst, ferr))
			}
		}

		// 6c. Direct PostgreSQL strict-RLS check via SET LOCAL ROLE ruxbase_api + ruxbase_rls token
		if canSetRLSRole && opts.Pool != nil {
			rlsTok, tokErr := journeys.FetchTenantRLSToken(ctx, opts.Client, baseURL, owner.Token, 60)
			if tokErr != nil {
				failCritical(fmt.Sprintf("fetch owner RLS token failed for %s: %v", ent.EntityID, tokErr))
			} else {
				var gotTenant string
				if qErr := queryAsRLSRole(ctx, opts.Pool, rlsTok, ent.EntityID, &gotTenant); qErr == nil && gotTenant == ent.TenantID {
					rep.RLSSQLVerifiedRows++
				} else {
					failCritical(fmt.Sprintf("strict-RLS SQL owner query failed for %s: tenant=%q err=%v", ent.EntityID, gotTenant, qErr))
				}
			}
			if hasForeign {
				fTok, tokErr := journeys.FetchTenantRLSToken(ctx, opts.Client, baseURL, foreign.Token, 60)
				if tokErr != nil {
					failCritical(fmt.Sprintf("fetch foreign RLS token failed for %s: %v", ent.EntityID, tokErr))
				} else {
					var leaked string
					qErr := queryAsRLSRole(ctx, opts.Pool, fTok, ent.EntityID, &leaked)
					if errors.Is(qErr, pgx.ErrNoRows) {
						rep.RLSSQLDeniedChecks++
					} else {
						failCritical(fmt.Sprintf("STRICT-RLS SQL CROSS-TENANT EXPOSURE on %s for %s: got=%q err=%v", ent.EntityID, foreign.TenantID, leaked, qErr))
					}
				}
			}
		}
	}
}

func queryAsRLSRole(ctx context.Context, pool *pgxpool.Pool, rlsToken, entityID string, tenantOut *string) error {
	tx, err := pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if _, err := tx.Exec(ctx,
		"SELECT set_config('role', 'ruxbase_api', true), set_config('ruxbase.token', $1, true), set_config('ruxbase.rule', 'view', true)",
		rlsToken,
	); err != nil {
		return err
	}
	if err := tx.QueryRow(ctx, "SELECT tenant_id FROM soak_items WHERE id = $1", entityID).Scan(tenantOut); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func classifySQLError(rep *IntegrityCheckReport, op string, err error) {
	if err == nil {
		return
	}
	rep.Passed = false
	rep.VerificationIncomplete = true
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "42501" {
		rep.PermissionErrors++
		rep.Failures = append(rep.Failures, fmt.Sprintf("permission denied (%s): %v", op, err))
		return
	}
	var netErr net.Error
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) || errors.As(err, &netErr) || strings.Contains(strings.ToLower(err.Error()), "connection") {
		rep.ConnectionErrors++
		rep.Failures = append(rep.Failures, fmt.Sprintf("connection error (%s): %v", op, err))
		return
	}
	rep.QueryErrors++
	rep.Failures = append(rep.Failures, fmt.Sprintf("query error (%s): %v", op, err))
}

func expectedChecksumForRow(opID, id, title string) string {
	if opID != "" {
		return journeys.CanonicalRecordChecksum(opID, title)
	}
	return sha256Hex(id + "|" + title)
}

func sha256Hex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

// TrendMetrics summarizes steady-state memory, goroutine, WAL, workload, and telemetry coverage.
type TrendMetrics struct {
	SampleCount            int     `json:"sampleCount"`
	ExpectedSamples        int     `json:"expectedSamples"`
	TelemetryCoveragePct   float64 `json:"telemetryCoveragePct"`
	MaxSampleGapSec        float64 `json:"maxSampleGapSec"`
	ClockRegressions       int     `json:"clockRegressions,omitempty"`
	WorkloadWindows        int     `json:"workloadWindows"`
	ActiveWorkloadWindows  int     `json:"activeWorkloadWindows"`
	WorkloadCoveragePct    float64 `json:"workloadCoveragePct"`
	MemoryMetricUsed       string  `json:"memoryMetricUsed"`
	HeapBaselineMiB        float64 `json:"heapBaselineMiB"`
	HeapFinalMiB           float64 `json:"heapFinalMiB"`
	HeapDriftPct           float64 `json:"heapDriftPct"`
	HeapSlopeMiBPerHour    float64 `json:"heapSlopeMiBPerHour"`
	RSSBaselineMiB         float64 `json:"rssBaselineMiB,omitempty"`
	RSSFinalMiB            float64 `json:"rssFinalMiB,omitempty"`
	RSSDriftPct            float64 `json:"rssDriftPct,omitempty"`
	GoroutinesBaseline     float64 `json:"goroutinesBaseline"`
	GoroutinesFinal        float64 `json:"goroutinesFinal"`
	GoroutinesDriftPct     float64 `json:"goroutinesDriftPct"`
	MaxPoolWaitCount       int64   `json:"maxPoolWaitCount"`
	PGMetricSamples        int     `json:"pgMetricSamples"`
	MaxRetainedWALBytes    int64   `json:"maxRetainedWalBytes"`
	MinDiskFreePct         float64 `json:"minDiskFreePct"`
	ReplicationSlotsStatus string  `json:"replicationSlotsStatus"`
	LogicalWALStatus       string  `json:"logicalWalStatus"`
	StandbyStatus          string  `json:"standbyStatus"`
}

// SSECoverageThresholds defines explicit minimum authenticated SSE subscription,
// per-subscriber/per-tenant delivery, and reconnect/replay coverage gates that prevent a campaign
// from passing when realtime security coverage did not actually execute across all intended principals.
type SSECoverageThresholds struct {
	MinAuthenticatedSubscriptions int64
	MinDistinctSubscribersBound   int
	MinDistinctSubscribersDeliv   int
	MinDistinctTenantsDelivered   int
	MinValidEventsReceived        int64
	MinPlannedReconnects          int64
	RequireReplay                 bool
	MaxMalformedEvents            int64
}

// DefaultSSECoverageThresholds derives explicit minimum SSE coverage thresholds
// for a campaign with expectedClients subscribers, expectedTenants tenants, elapsed workload duration, and committed mutations.
func DefaultSSECoverageThresholds(expectedClients, expectedTenants int, elapsed time.Duration, mutationsCommitted int64) SSECoverageThresholds {
	if expectedClients <= 0 {
		return SSECoverageThresholds{}
	}
	th := SSECoverageThresholds{
		MinAuthenticatedSubscriptions: int64(expectedClients),
		MinDistinctSubscribersBound:   expectedClients,
		MinValidEventsReceived:        1,
		MaxMalformedEvents:            0,
	}
	if mutationsCommitted >= 50 {
		th.MinValidEventsReceived = max(int64(expectedClients), 10)
		th.MinDistinctSubscribersDeliv = expectedClients
		if expectedTenants > 0 {
			th.MinDistinctTenantsDelivered = min(expectedTenants, expectedClients)
		}
	}
	if elapsed >= 15*time.Minute {
		th.MinPlannedReconnects = 1
		if mutationsCommitted >= 50 {
			th.RequireReplay = true
		}
	}
	return th
}

// EvaluateSSECoverage enforces fail-closed SSE subscription, per-subscriber/tenant delivery,
// replay, resync-completion, and malformed-event gates.
func EvaluateSSECoverage(cp state.Checkpoint, elapsed time.Duration, th SSECoverageThresholds) []string {
	return EvaluateSSECoverageWithEvidence(cp, elapsed, th, nil)
}

// EvaluateSSECoverageWithEvidence is EvaluateSSECoverage with optional positive credit. Credit comes
// only from a valid, finalized, signed V2 evidence report; legacy aggregate counters never earn any.
func EvaluateSSECoverageWithEvidence(cp state.Checkpoint, elapsed time.Duration, th SSECoverageThresholds, ev *SSERecoveryEvidenceReport) []string {
	credited := ev != nil && ev.SchemaVersion == state.SSERecoveryEvidenceSchemaV2 && ev.EvidenceValid && ev.Finalized
	replayCredit := credited && ev.ReplayCoverageEstablished
	recoveryCredit := credited && ev.FormalRecoveryCompleted && int64(ev.GenerationCount) == cp.SSEResyncRequests
	var reasons []string
	// Evaluation is only called when SSE coverage is required.
	if cp.ExpectedSSEClients <= 0 {
		reasons = append(reasons, "SSE coverage requires a positive expected client count")
	}
	th.MinAuthenticatedSubscriptions = max(th.MinAuthenticatedSubscriptions, int64(max(cp.ExpectedSSEClients, 1)))
	th.MinDistinctSubscribersBound = max(th.MinDistinctSubscribersBound, max(cp.ExpectedSSEClients, 1))
	th.MinValidEventsReceived = max(th.MinValidEventsReceived, 1)
	th.MinDistinctSubscribersDeliv = max(th.MinDistinctSubscribersDeliv, 1)
	if cp.SSESubSuccess == 0 && cp.SSESubFailures > 0 {
		reasons = append(reasons, fmt.Sprintf("SSE subscription failure: 0 authenticated subscriptions succeeded (%d failures, classes=%v)", cp.SSESubFailures, cp.SSESubFailuresByClass))
	}
	if th.MinAuthenticatedSubscriptions > 0 && cp.SSESubSuccess < th.MinAuthenticatedSubscriptions {
		reasons = append(reasons, fmt.Sprintf("SSE authenticated subscription coverage insufficient: %d < minimum %d", cp.SSESubSuccess, th.MinAuthenticatedSubscriptions))
	}
	if th.MinDistinctSubscribersBound > 0 && cp.SSEDistinctSubscribersBound < th.MinDistinctSubscribersBound {
		reasons = append(reasons, fmt.Sprintf("SSE distinct intended subscribers bound insufficient: %d < minimum %d", cp.SSEDistinctSubscribersBound, th.MinDistinctSubscribersBound))
	}
	if th.MinValidEventsReceived > 0 && cp.SSEEventsRecv < th.MinValidEventsReceived {
		reasons = append(reasons, fmt.Sprintf("SSE valid application event coverage insufficient: %d < minimum %d", cp.SSEEventsRecv, th.MinValidEventsReceived))
	}
	if th.MinDistinctSubscribersDeliv > 0 && cp.SSEDistinctSubscribersDeliv < th.MinDistinctSubscribersDeliv {
		reasons = append(reasons, fmt.Sprintf("SSE distinct subscribers receiving application events insufficient: %d < minimum %d", cp.SSEDistinctSubscribersDeliv, th.MinDistinctSubscribersDeliv))
	}
	if th.MinDistinctTenantsDelivered > 0 && cp.SSEDistinctTenantsDeliv < th.MinDistinctTenantsDelivered {
		reasons = append(reasons, fmt.Sprintf("SSE distinct tenants receiving application events insufficient: %d < minimum %d", cp.SSEDistinctTenantsDeliv, th.MinDistinctTenantsDelivered))
	}
	if th.MinPlannedReconnects > 0 && cp.SSEPlannedReconnects < th.MinPlannedReconnects {
		reasons = append(reasons, fmt.Sprintf("SSE planned reconnect coverage insufficient: %d < minimum %d", cp.SSEPlannedReconnects, th.MinPlannedReconnects))
	}
	// Containment: legacy aggregate counters cannot prove either replay origin or
	// full baseline reconciliation. No formal recovery evidence is available yet.
	if cp.SSEReplayEventsRecv != 0 {
		reasons = append(reasons, "SSE replay counter lacks independently verified origin evidence")
	}
	if th.RequireReplay && !replayCredit {
		reasons = append(reasons, "SSE reconnect replay coverage missing: independently verified replay unavailable")
	}
	if cp.SSEResyncRequests < 0 || cp.SSEResyncCompleted < 0 || cp.SSEOutstandingResync < 0 ||
		cp.SSEUnknownOriginEvents < 0 || cp.SSEEventsDuringRecovery < 0 || cp.SSEEventsRecv < 0 {
		reasons = append(reasons, "SSE recovery evidence contains negative counters")
	}
	if cp.SSEResyncCompleted != 0 {
		reasons = append(reasons, "SSE recovery completion lacks independently verified baseline evidence")
	}
	if cp.SSEResyncCompleted > cp.SSEResyncRequests {
		reasons = append(reasons, "SSE recovery completions exceed requests")
	}
	if (cp.SSEResyncRequests > 0 || cp.SSEOutstandingResync > 0) && !recoveryCredit {
		reasons = append(reasons, fmt.Sprintf("SSE resynchronization incomplete: %d request(s), %d outstanding; independently verified baseline unavailable", cp.SSEResyncRequests, cp.SSEOutstandingResync))
	}
	if cp.SSERecoveryEvidenceMode != "" && cp.SSERecoveryEvidenceMode != state.SSERecoveryEvidenceContainmentV1 {
		reasons = append(reasons, "SSE recovery evidence mode unsupported")
	}
	if cp.SSERecoveryEvidenceMode == state.SSERecoveryEvidenceContainmentV1 && cp.SSEUnknownOriginEvents != cp.SSEEventsRecv {
		reasons = append(reasons, "SSE containment origin inventory does not match delivered application frames")
	}
	if cp.SSERecoveryEvidenceMode == "" && (cp.SSEUnknownOriginEvents != 0 || cp.SSEEventsDuringRecovery != 0 || cp.SSEOutstandingResync != 0) {
		reasons = append(reasons, "SSE containment counters lack evidence mode")
	}
	if cp.SSEOutstandingResync != cp.SSEResyncRequests || cp.SSEUnknownOriginEvents > cp.SSEEventsRecv ||
		cp.SSEEventsDuringRecovery > cp.SSEUnknownOriginEvents {
		reasons = append(reasons, "SSE recovery or origin counters are inconsistent")
	}
	if cp.SSEMalformedEvents > th.MaxMalformedEvents {
		reasons = append(reasons, fmt.Sprintf("SSE malformed event payload count %d > allowed %d", cp.SSEMalformedEvents, th.MaxMalformedEvents))
	}
	if cp.SSEEventsRecv == 0 && cp.SSEUnexpectedReconnects > 0 {
		reasons = append(reasons, fmt.Sprintf("SSE reconnect storm without event delivery: unexpectedReconnects=%d eventsRecv=0", cp.SSEUnexpectedReconnects))
	}
	return reasons
}

// ReconcileOptions parameterizes reconciliation and audit duration/mode validation.
type ReconcileOptions struct {
	RequiredHours                float64
	RequiredSeconds              int64
	ExpectedMode                 string // optional: "pilot" or "soak"
	RequireSSECoverage           bool
	SSECoverage                  *SSECoverageThresholds
	SSERecoveryEvidenceIdentity  *state.SSERecoveryEvidenceIdentity
	SSERecoveryEvidencePublicKey ed25519.PublicKey
	// RequireSSERecoveryEvidence makes signed SSE recovery evidence a mandatory
	// formal-acceptance input. It needs the external identity and public key.
	RequireSSERecoveryEvidence bool
}

// FormalProfileReport records which qualification profile was enforced and which of its mandatory
// dimensions were actually evaluated. A qualifying verdict requires every dimension evaluated.
type FormalProfileReport struct {
	ID        string   `json:"id"`
	SHA256    string   `json:"sha256"`
	Bound     bool     `json:"bound"`    // manifest and checkpoint both carry this tool's profile
	Tampered  bool     `json:"tampered"` // a binding is present but differs from the compiled-in profile
	Required  []string `json:"required"`
	Evaluated []string `json:"evaluated"`
}

// verifyFormalProfile enforces the compiled-in profile for a qualifying campaign. The profile is not
// read from the evidence directory and cannot be removed, weakened or replaced by editing it.
func verifyFormalProfile(rep *ReconciliationReport, cp state.Checkpoint, manifest state.BoundProfile, candidate state.CandidateManifest, identity *state.SSERecoveryEvidenceIdentity) {
	want := state.CurrentProfileBinding()
	profile := state.FormalRealtimeProfile()
	pr := &FormalProfileReport{ID: want.ID, SHA256: want.SHA256, Required: profile.Dimensions}
	rep.FormalProfile = pr

	cpBound := state.BoundProfile{ID: cp.QualificationProfileID, SHA256: cp.QualificationProfileSHA256}
	switch {
	case manifest == (state.BoundProfile{}) || cpBound == (state.BoundProfile{}):
		rep.MissingEvidence = append(rep.MissingEvidence, "qualification profile "+want.ID+" is not bound to the frozen candidate and checkpoint")
	case manifest != want || cpBound != want:
		pr.Tampered = true
		rep.FailureReasons = append(rep.FailureReasons, "qualification profile binding does not match the profile of this verifier ("+want.ID+")")
	default:
		pr.Bound = true
	}

	// The signed evidence must be about THIS frozen candidate, not a replaced or unrelated one.
	if identity != nil && candidate.GitCommitSHA != "" {
		if identity.AppRevision != candidate.GitCommitSHA || !strings.EqualFold(identity.AppBinarySHA256, candidate.LinuxBinarySHA256) {
			rep.FailureReasons = append(rep.FailureReasons, "signed evidence identity does not match the frozen candidate revision/binary")
		}
	}

	ev := rep.SSERecoveryEvidence
	if cp.ExpectedSSEClients <= 0 {
		rep.FailureReasons = append(rep.FailureReasons, "SSE coverage was not evaluated for a formal qualification campaign")
	}
	if rep.SSECoverageChecked {
		pr.Evaluated = append(pr.Evaluated, state.DimSSECoverage)
	}
	if ev != nil && ev.EvidenceValid && ev.Finalized {
		if ev.SchemaVersion != profile.EvidenceSchemaVersion {
			rep.FailureReasons = append(rep.FailureReasons, "the formal profile requires signed SSE recovery evidence schema V2")
		} else {
			// Signed, reconciled outcomes exist; whether they pass is decided by the mandatory gate.
			pr.Evaluated = append(pr.Evaluated, state.DimSignedLedger, state.DimReplayEvidence, state.DimRecoveryEvidence)
		}
	}
	for _, dim := range profile.Dimensions {
		found := false
		for _, e := range pr.Evaluated {
			found = found || e == dim
		}
		if !found {
			rep.MissingEvidence = append(rep.MissingEvidence, "qualification profile dimension not evaluated: "+dim)
		}
	}
}

const (
	SSERecoveryEvidenceRoleDiagnostic = "DIAGNOSTIC_VERDICT_NEUTRAL"
	SSERecoveryEvidenceRoleMandatory  = "MANDATORY_FORMAL_ACCEPTANCE"
)

// mandatorySSERecoveryEvidenceReasons returns why a missing, invalid, incomplete
// or unresolved subreport must not support formal acceptance. It never invents
// recovery: diagnostic baselines and unresolved generations are not completion.
func mandatorySSERecoveryEvidenceReasons(r *SSERecoveryEvidenceReport) (missing, failures []string) {
	switch {
	case r == nil:
		missing = append(missing, "mandatory SSE recovery evidence is absent")
	case !r.EvidenceValid || !r.Finalized || len(r.FailureReasons) > 0:
		missing = append(missing, fmt.Sprintf("mandatory SSE recovery evidence is invalid or incomplete: %s", strings.Join(r.FailureReasons, "; ")))
	case r.SchemaVersion != state.SSERecoveryEvidenceSchemaV2:
		// Schema V1 is diagnostic only: it can never carry formal completion or replay credit.
		if len(r.UnresolvedGenerations) > 0 || r.FormalRecoveryCompleted || r.ReplayCoverageEstablished {
			failures = append(failures, fmt.Sprintf("diagnostic (V1) SSE recovery evidence leaves %d unresolved generation(s); formal recovery is not established", len(r.UnresolvedGenerations)))
		}
	default:
		if len(r.UnresolvedGenerations) > 0 || !r.FormalRecoveryCompleted {
			failures = append(failures, fmt.Sprintf("SSE recovery evidence leaves %d unresolved generation(s); formal recovery is not established", len(r.UnresolvedGenerations)))
		}
		if !r.ReplayCoverageEstablished {
			failures = append(failures, "SSE replay coverage is not established by independently reconciled evidence")
		}
		// An interrupted process with verified continuity stays eligible under the existing approved
		// interruption policy (enforced elsewhere); its unsigned work earns no credit, and any
		// generation it left outstanding is already counted as unresolved above.
	}
	return missing, failures
}

// ReconciliationReport is the Phase 11 formal qualification evaluation.
type ReconciliationReport struct {
	CampaignID              string                     `json:"campaignId"`
	Mode                    string                     `json:"mode,omitempty"`
	LifecycleStatus         string                     `json:"lifecycleStatus,omitempty"`
	NonQualifyingDevMode    bool                       `json:"nonQualifyingDevMode,omitempty"`
	GeneratedAtUTC          string                     `json:"generatedAtUtc"`
	VerifierVersion         string                     `json:"verifierVersion"`
	Verdict                 string                     `json:"verdict"` // PASS, FAIL, INCOMPLETE
	OfficialStartUTC        string                     `json:"officialStartUtc"`
	FinalTimestampUTC       string                     `json:"finalTimestampUtc"`
	ElapsedSeconds          float64                    `json:"elapsedSeconds"`
	RequiredSeconds         int64                      `json:"requiredSeconds"`
	ElapsedHours            float64                    `json:"elapsedHours"`
	RequiredHours           float64                    `json:"requiredHours"`
	CandidateFrozen         bool                       `json:"candidateFrozen"`
	DeployedBinaryVerified  bool                       `json:"deployedBinaryVerified"`
	IsolationPassed         bool                       `json:"isolationPassed"`
	WorkerHeartbeatVerified bool                       `json:"workerHeartbeatVerified"`
	IntegrityChecksPassed   int                        `json:"integrityChecksPassed"`
	IntegrityChecksFailed   int                        `json:"integrityChecksFailed"`
	Trends                  TrendMetrics               `json:"trends"`
	CrossTenantLeaks        int64                      `json:"crossTenantLeaks"`
	HTTPCrossTenantLeaks    int64                      `json:"httpCrossTenantLeaks"`
	SSECrossTenantLeaks     int64                      `json:"sseCrossTenantLeaks"`
	SSECoverageChecked      bool                       `json:"sseCoverageChecked,omitempty"`
	SSECoveragePassed       bool                       `json:"sseCoveragePassed,omitempty"`
	SSESubSuccess           int64                      `json:"sseSubSuccess,omitempty"`
	SSESubFailures          int64                      `json:"sseSubFailures,omitempty"`
	SSEEventsRecv           int64                      `json:"sseEventsRecv,omitempty"`
	SSEReplayEventsRecv     int64                      `json:"sseReplayEventsRecv,omitempty"`
	SSEUnknownOriginEvents  int64                      `json:"sseUnknownOriginEvents,omitempty"`
	SSEEventsDuringRecovery int64                      `json:"sseEventsDuringRecovery,omitempty"`
	SSEOutstandingResync    int64                      `json:"sseOutstandingResync,omitempty"`
	SSEResyncRequests       int64                      `json:"sseResyncRequests,omitempty"`
	SSEResyncCompleted      int64                      `json:"sseResyncCompleted,omitempty"`
	SSERecoveryEvidenceMode string                     `json:"sseRecoveryEvidenceMode,omitempty"`
	SSERecoveryEvidence     *SSERecoveryEvidenceReport `json:"sseRecoveryEvidence,omitempty"`
	SSERecoveryEvidenceRole string                     `json:"sseRecoveryEvidenceRole,omitempty"`
	FormalProfile           *FormalProfileReport       `json:"formalProfile,omitempty"`
	SSEPlannedReconnects    int64                      `json:"ssePlannedReconnects,omitempty"`
	SSEUnexpectedReconnects int64                      `json:"sseUnexpectedReconnects,omitempty"`
	IntegrityViolations     int64                      `json:"integrityViolations"`
	LedgerPersistErrors     int64                      `json:"ledgerPersistErrors"`
	DisqualifyingInterrupts int                        `json:"disqualifyingInterruptions"`
	BackupVerificationsOK   int                        `json:"backupVerificationsOk"`
	BackupVerificationsFail int                        `json:"backupVerificationsFail"`
	BackupRecoveryScope     string                     `json:"backupRecoveryScope,omitempty"`
	FaultDrillsCompleted    []string                   `json:"faultDrillsCompleted"`
	MissingEvidence         []string                   `json:"missingEvidence,omitempty"`
	FailureReasons          []string                   `json:"failureReasons,omitempty"`
}

// Reconcile evaluates a completed campaign directory using requiredHours converted to exact seconds.
func Reconcile(dir string, requiredHours float64) (*ReconciliationReport, error) {
	return ReconcileWithOptions(dir, ReconcileOptions{RequiredHours: requiredHours})
}

// ReconcileWithOptions evaluates a completed campaign directory against exact qualification rules.
// Any missing mandatory evidence produces INCOMPLETE; any critical integrity defect, clock regression,
// or non-qualifying state produces FAIL.
func ReconcileWithOptions(dir string, opts ReconcileOptions) (*ReconciliationReport, error) {
	reqSec := opts.RequiredSeconds
	if reqSec <= 0 {
		hours := opts.RequiredHours
		if hours <= 0 {
			if opts.ExpectedMode == "pilot" {
				reqSec = state.PilotRequiredSeconds
			} else {
				reqSec = state.SoakRequiredSeconds
			}
		} else {
			reqSec = int64(math.Round(hours * 3600.0))
		}
	}

	rep := &ReconciliationReport{
		GeneratedAtUTC:  time.Now().UTC().Format(time.RFC3339),
		VerifierVersion: VerifierVersion,
		RequiredSeconds: reqSec,
		RequiredHours:   math.Round((float64(reqSec)/3600.0)*1000) / 1000,
		Verdict:         "PASS",
	}

	// 1. Load checkpoint
	cpRaw, err := os.ReadFile(filepath.Join(dir, "state.json"))
	if err != nil {
		rep.Verdict = "INCOMPLETE"
		rep.MissingEvidence = append(rep.MissingEvidence, "state.json")
		return rep, nil
	}
	var cp state.Checkpoint
	if err := json.Unmarshal(cpRaw, &cp); err != nil {
		return nil, fmt.Errorf("parse state.json: %w", err)
	}
	rep.CampaignID = cp.CampaignID
	rep.Mode = cp.Mode
	rep.LifecycleStatus = string(cp.Status)
	rep.NonQualifyingDevMode = cp.NonQualifyingDevMode
	rep.CrossTenantLeaks = cp.CrossTenantLeaks
	rep.HTTPCrossTenantLeaks = cp.HTTPCrossTenantLeaks
	rep.SSECrossTenantLeaks = cp.SSECrossTenantLeaks
	rep.IntegrityViolations = cp.IntegrityViolations
	rep.LedgerPersistErrors = cp.LedgerPersistErrors

	// Enforce minimum canonical wall-clock seconds per formal mode
	if cp.Mode == "pilot" || opts.ExpectedMode == "pilot" {
		if reqSec < state.PilotRequiredSeconds {
			reqSec = state.PilotRequiredSeconds
		}
	} else {
		if reqSec < state.SoakRequiredSeconds {
			reqSec = state.SoakRequiredSeconds
		}
	}
	rep.RequiredSeconds = reqSec
	rep.RequiredHours = math.Round((float64(reqSec)/3600.0)*1000) / 1000

	if opts.ExpectedMode != "" && cp.Mode != "" && cp.Mode != opts.ExpectedMode {
		rep.FailureReasons = append(rep.FailureReasons, fmt.Sprintf("campaign mode mismatch: state=%q expected=%q", cp.Mode, opts.ExpectedMode))
	}
	if cp.NonQualifyingDevMode || cp.Mode == "dev" || (cp.TargetDurationSec > 0 && cp.TargetDurationSec < float64(state.PilotRequiredSeconds)) {
		rep.FailureReasons = append(rep.FailureReasons, "shortened/development duration cannot earn formal pilot or W11-05 certification")
	}

	if cp.OfficialStartUTC.IsZero() {
		rep.MissingEvidence = append(rep.MissingEvidence, "officialStartUtc")
	} else {
		rep.OfficialStartUTC = cp.OfficialStartUTC.Format(time.RFC3339)
		if !cp.InitializedAtUTC.IsZero() && cp.OfficialStartUTC.Before(cp.InitializedAtUTC) {
			rep.FailureReasons = append(rep.FailureReasons, fmt.Sprintf("clock regression: officialStartUtc (%s) precedes initializedAtUtc (%s)", cp.OfficialStartUTC.Format(time.RFC3339Nano), cp.InitializedAtUTC.Format(time.RFC3339Nano)))
		}
	}

	if cp.FinalWorkloadHeartbeatUTC.IsZero() {
		rep.MissingEvidence = append(rep.MissingEvidence, "finalWorkloadHeartbeatUtc (active workload completion heartbeat required)")
	} else {
		rep.FinalTimestampUTC = cp.FinalWorkloadHeartbeatUTC.Format(time.RFC3339)
		if !cp.OfficialStartUTC.IsZero() {
			elapsed := cp.FinalWorkloadHeartbeatUTC.Sub(cp.OfficialStartUTC)
			if elapsed < 0 {
				rep.FailureReasons = append(rep.FailureReasons, fmt.Sprintf("clock regression: finalWorkloadHeartbeatUtc (%s) precedes officialStartUtc (%s)", cp.FinalWorkloadHeartbeatUTC.Format(time.RFC3339Nano), cp.OfficialStartUTC.Format(time.RFC3339Nano)))
			} else {
				rep.ElapsedSeconds = elapsed.Seconds()
				// Floor for display only; qualification compares exact Duration below.
				rep.ElapsedHours = math.Floor(elapsed.Hours()*1000) / 1000
				if elapsed < time.Duration(reqSec)*time.Second {
					rep.MissingEvidence = append(rep.MissingEvidence, fmt.Sprintf("exact qualifying workload duration %.3fs (%dh) < required %ds", elapsed.Seconds(), int64(elapsed/time.Hour), reqSec))
				}
			}
		}
	}

	switch cp.Status {
	case state.StatusPilotFailed, state.StatusFailed:
		rep.FailureReasons = append(rep.FailureReasons, fmt.Sprintf("terminal campaign status is %s", cp.Status))
	case state.StatusPilotPassed:
		if cp.Mode != "pilot" {
			rep.FailureReasons = append(rep.FailureReasons, fmt.Sprintf("terminal status PILOT_PASSED invalid for mode %q", cp.Mode))
		}
		if opts.ExpectedMode == "soak" || reqSec >= state.SoakRequiredSeconds {
			rep.FailureReasons = append(rep.FailureReasons, "pilot completion (PILOT_PASSED) cannot satisfy official 168-hour W11-05 qualification")
		}
	case state.StatusSoakCompletedPendingAudit, state.StatusVerified:
		if cp.Mode == "pilot" || opts.ExpectedMode == "pilot" {
			rep.FailureReasons = append(rep.FailureReasons, fmt.Sprintf("soak terminal status %s invalid for pilot verification", cp.Status))
		}
	case state.StatusDevCompleted:
		rep.FailureReasons = append(rep.FailureReasons, "development-duration campaign status cannot qualify for formal certification")
	default:
		rep.MissingEvidence = append(rep.MissingEvidence, fmt.Sprintf("early termination or non-terminal campaign state: %s", cp.Status))
	}

	// 2. Verify candidate provenance manifest & deployed executable digest
	manPath := filepath.Join(dir, "candidate-manifest.json")
	var manifestProfile state.BoundProfile
	var manifestCandidate state.CandidateManifest
	if manRaw, err := os.ReadFile(manPath); err == nil {
		var man state.CandidateManifest
		if uErr := json.Unmarshal(manRaw, &man); uErr != nil {
			rep.FailureReasons = append(rep.FailureReasons, fmt.Sprintf("corrupt candidate-manifest.json: %v", uErr))
		} else {
			manifestProfile = state.BoundProfile{ID: man.QualificationProfileID, SHA256: man.QualificationProfileSHA256}
			manifestCandidate = man
			if man.CampaignID != "" && cp.CampaignID != "" && man.CampaignID != cp.CampaignID {
				rep.FailureReasons = append(rep.FailureReasons, fmt.Sprintf("candidate-manifest campaign ID mismatch: %q != %q", man.CampaignID, cp.CampaignID))
			}
			rep.CandidateFrozen = man.GitCommitSHA != "" && man.LinuxBinarySHA256 != "" && man.PostgresVersion != "" && man.AppliedMigrationsCount > 0
			rep.DeployedBinaryVerified = man.DeployedBinaryVerified && man.DeployedBinarySHA256 != "" && man.DeployedBinarySHA256 == man.LinuxBinarySHA256
			rep.IsolationPassed = man.IsolationPassed
			if !rep.CandidateFrozen {
				rep.MissingEvidence = append(rep.MissingEvidence, "candidate-manifest.json incomplete (missing git/binary/postgres/migrations provenance)")
			}
			if !rep.DeployedBinaryVerified {
				rep.MissingEvidence = append(rep.MissingEvidence, "deployed binary digest verification missing or mismatched")
			}
			if !rep.IsolationPassed {
				rep.FailureReasons = append(rep.FailureReasons, "mandatory staging host isolation not satisfied ("+man.IsolationNote+")")
			}
		}
	} else {
		rep.MissingEvidence = append(rep.MissingEvidence, "candidate-manifest.json")
	}

	// 3. Verify worker heartbeat campaign binding
	hbPath := filepath.Join(dir, "worker-heartbeat.json")
	if hbRaw, err := os.ReadFile(hbPath); err == nil {
		var hb state.WorkerHeartbeat
		if uErr := json.Unmarshal(hbRaw, &hb); uErr != nil {
			rep.FailureReasons = append(rep.FailureReasons, fmt.Sprintf("corrupt worker-heartbeat.json: %v", uErr))
		} else if hb.CampaignID != cp.CampaignID {
			rep.FailureReasons = append(rep.FailureReasons, fmt.Sprintf("worker campaign ID mismatch: %q != %q", hb.CampaignID, cp.CampaignID))
		} else if hb.IntegrityErrors > 0 || hb.MultipartErrors > 0 {
			rep.FailureReasons = append(rep.FailureReasons, fmt.Sprintf("worker reported integrityErrors=%d multipartErrors=%d", hb.IntegrityErrors, hb.MultipartErrors))
		} else {
			rep.WorkerHeartbeatVerified = true
		}
	} else {
		rep.MissingEvidence = append(rep.MissingEvidence, "worker-heartbeat.json (campaign-bound worker heartbeat required)")
	}

	// 4. Analyze 60-second telemetry samples & workload continuity
	samples, err := loadTelemetrySamples(filepath.Join(dir, "metrics.jsonl"))
	if err != nil {
		if os.IsNotExist(err) {
			rep.MissingEvidence = append(rep.MissingEvidence, "metrics.jsonl")
		} else {
			rep.FailureReasons = append(rep.FailureReasons, fmt.Sprintf("unreadable/corrupt metrics.jsonl: %v", err))
		}
	} else if len(samples) == 0 {
		rep.MissingEvidence = append(rep.MissingEvidence, "metrics.jsonl")
	} else {
		trendHours := rep.ElapsedHours
		if trendHours <= 0 {
			trendHours = float64(reqSec) / 3600.0
		}
		rep.Trends = computeTrends(samples, trendHours)
		if rep.Trends.ClockRegressions > 0 {
			rep.FailureReasons = append(rep.FailureReasons, fmt.Sprintf("clock regression detected in metrics.jsonl (%d out-of-order timestamp(s))", rep.Trends.ClockRegressions))
		}
	}
	if wErr := loadWorkloadContinuity(filepath.Join(dir, "workload.jsonl"), &rep.Trends); wErr != nil {
		if os.IsNotExist(wErr) {
			rep.MissingEvidence = append(rep.MissingEvidence, "workload.jsonl")
		} else {
			rep.FailureReasons = append(rep.FailureReasons, fmt.Sprintf("unreadable/corrupt workload.jsonl: %v", wErr))
		}
	} else if rep.Trends.WorkloadWindows == 0 {
		rep.MissingEvidence = append(rep.MissingEvidence, "workload.jsonl (zero workload windows)")
	}

	// 5. Inspect integrity verification ledger: EVERY mandatory check must belong to this campaign/interval
	// and pass cleanly; an earlier failed/incomplete check MUST NOT be erased by a later pass.
	intChecks, intErr := loadIntegrityChecks(filepath.Join(dir, "integrity.jsonl"))
	if intErr != nil {
		rep.FailureReasons = append(rep.FailureReasons, fmt.Sprintf("unreadable integrity.jsonl: %v", intErr))
	} else if len(intChecks) == 0 {
		rep.MissingEvidence = append(rep.MissingEvidence, "integrity.jsonl (at least 1 verified integrity check required)")
	} else {
		for idx, ic := range intChecks {
			if cp.CampaignID != "" && ic.CampaignID != cp.CampaignID {
				rep.FailureReasons = append(rep.FailureReasons, fmt.Sprintf("integrity check #%d campaign ID mismatch: got %q want %q", idx+1, ic.CampaignID, cp.CampaignID))
			}
			if !cp.OfficialStartUTC.IsZero() && ic.TimestampUTC != "" {
				if icTS, tErr := time.Parse(time.RFC3339, ic.TimestampUTC); tErr != nil {
					rep.FailureReasons = append(rep.FailureReasons, fmt.Sprintf("integrity check #%d invalid timestamp %q: %v", idx+1, ic.TimestampUTC, tErr))
				} else if icTS.Before(cp.OfficialStartUTC.Truncate(time.Second)) {
					rep.FailureReasons = append(rep.FailureReasons, fmt.Sprintf("integrity check #%d timestamp %s precedes campaign start %s", idx+1, ic.TimestampUTC, cp.OfficialStartUTC.Format(time.RFC3339)))
				}
			}
			if ic.Passed && !ic.VerificationIncomplete {
				rep.IntegrityChecksPassed++
			} else {
				rep.IntegrityChecksFailed++
			}
		}
		if rep.IntegrityChecksFailed > 0 {
			rep.FailureReasons = append(rep.FailureReasons, fmt.Sprintf("%d mandatory integrity check(s) failed or incomplete (unresolved historical check cannot be erased by later pass)", rep.IntegrityChecksFailed))
		}
		lastIC := intChecks[len(intChecks)-1]
		if !lastIC.Passed || lastIC.VerificationIncomplete {
			rep.FailureReasons = append(rep.FailureReasons, fmt.Sprintf("final integrity check failed/incomplete: %v", lastIC.Failures))
		}
		if cp.MutationsCommitted > 0 && !lastIC.FullReconcile {
			rep.MissingEvidence = append(rep.MissingEvidence, "final integrity check did not execute FullReconcile over full ledger")
		}
	}

	// 6. Inspect interruptions
	interrupts, ivErr := loadInterruptions(filepath.Join(dir, "interruptions.jsonl"))
	if ivErr != nil && !os.IsNotExist(ivErr) {
		rep.FailureReasons = append(rep.FailureReasons, fmt.Sprintf("unreadable interruptions.jsonl: %v", ivErr))
	}
	for _, iv := range interrupts {
		if iv.Disqualifying {
			rep.DisqualifyingInterrupts++
			rep.FailureReasons = append(rep.FailureReasons, fmt.Sprintf("disqualifying interruption (%s): %.1fs — %s", iv.Kind, iv.GapSeconds, iv.Detail))
		}
	}

	// 7. Inspect backup/restore verification logs (must match campaignId & complete restoration proof)
	bOK, bFail, bScope, bDetails, bErr := countBackupResults(filepath.Join(dir, "backups.jsonl"), cp.CampaignID)
	rep.BackupVerificationsOK = bOK
	rep.BackupVerificationsFail = bFail
	rep.BackupRecoveryScope = bScope
	if bErr != nil {
		rep.FailureReasons = append(rep.FailureReasons, fmt.Sprintf("backups.jsonl validation error: %v", bErr))
	} else if bOK == 0 {
		rep.MissingEvidence = append(rep.MissingEvidence, "backups.jsonl (at least 1 verified online backup + complete isolated restore required)")
	}
	if bFail > 0 {
		rep.FailureReasons = append(rep.FailureReasons, fmt.Sprintf("%d backup/restore verification failure(s) (%s)", bFail, strings.Join(bDetails, "; ")))
	}

	// 8. Inspect scheduled fault drills (H24, H72, H120) for 168h campaigns
	faults, fErr := loadFaultResults(filepath.Join(dir, "faults.jsonl"))
	if fErr != nil && !os.IsNotExist(fErr) {
		rep.FailureReasons = append(rep.FailureReasons, fmt.Sprintf("unreadable/corrupt faults.jsonl: %v", fErr))
	}
	for _, f := range faults {
		if f.Passed {
			rep.FaultDrillsCompleted = append(rep.FaultDrillsCompleted, f.Drill)
		} else {
			rep.FailureReasons = append(rep.FailureReasons, fmt.Sprintf("fault drill %s failed: %s", f.Drill, f.Detail))
		}
	}
	if reqSec >= state.SoakRequiredSeconds {
		for _, needed := range []string{"hour24_worker_kill", "hour72_pg_disconnect", "hour120_backup_restore"} {
			if !contains(rep.FaultDrillsCompleted, needed) {
				rep.MissingEvidence = append(rep.MissingEvidence, "fault drill "+needed)
			}
		}
	}

	// 9. Evaluate formal acceptance thresholds
	if cp.AttemptedOps == 0 || cp.SuccessfulOps == 0 || cp.HTTPRequestsSucceeded == 0 {
		rep.FailureReasons = append(rep.FailureReasons, "zero successful HTTP workload operations recorded")
	}
	if cp.LedgerPersistErrors > 0 {
		rep.FailureReasons = append(rep.FailureReasons, fmt.Sprintf("%d durable ledger persistence failure(s)", cp.LedgerPersistErrors))
	}
	if cp.CrossTenantLeaks > 0 || cp.HTTPCrossTenantLeaks > 0 || cp.SSECrossTenantLeaks > 0 {
		rep.FailureReasons = append(rep.FailureReasons, fmt.Sprintf("CRITICAL: %d cross-tenant leak(s) (http=%d sse=%d)", cp.CrossTenantLeaks, cp.HTTPCrossTenantLeaks, cp.SSECrossTenantLeaks))
	}
	if (cp.HTTPCrossTenantLeaks > 0 || cp.SSECrossTenantLeaks > 0 || cp.CrossTenantLeaks > 0) &&
		cp.HTTPCrossTenantLeaks+cp.SSECrossTenantLeaks != cp.CrossTenantLeaks {
		rep.FailureReasons = append(rep.FailureReasons, fmt.Sprintf("cross-tenant leak counter mismatch: total=%d http=%d sse=%d", cp.CrossTenantLeaks, cp.HTTPCrossTenantLeaks, cp.SSECrossTenantLeaks))
	}
	if cp.IntegrityViolations > 0 {
		rep.FailureReasons = append(rep.FailureReasons, fmt.Sprintf("CRITICAL: %d integrity violation(s)", cp.IntegrityViolations))
	}
	// Formal qualification profile: when the campaign is qualifying, the requirements come from the profile
	// compiled into this tool, never from flags or from values the evidence directory could edit.
	formal := !(cp.NonQualifyingDevMode || cp.Mode == "dev" || (cp.TargetDurationSec > 0 && cp.TargetDurationSec < float64(state.PilotRequiredSeconds)))
	if formal {
		opts.RequireSSERecoveryEvidence = true
		opts.RequireSSECoverage = true
	}

	_, ledgerStatErr := os.Stat(filepath.Join(dir, "sse-recovery.jsonl"))
	ledgerEnabled := cp.SSERecoveryEvidenceSeq > 0 || cp.SSERecoveryEvidenceHash != "" ||
		ledgerStatErr == nil || !os.IsNotExist(ledgerStatErr)
	if ledgerEnabled {
		if opts.SSERecoveryEvidenceIdentity == nil || len(opts.SSERecoveryEvidencePublicKey) != ed25519.PublicKeySize {
			rep.SSERecoveryEvidence = &SSERecoveryEvidenceReport{
				CampaignID:                cp.CampaignID,
				FormalRecoveryCompleted:   false,
				ReplayCoverageEstablished: false,
				FailureReasons:            []string{"external expected identity and trusted public key are required"},
			}
		} else if ledgerStatErr != nil && !os.IsNotExist(ledgerStatErr) {
			rep.SSERecoveryEvidence = &SSERecoveryEvidenceReport{
				CampaignID:                cp.CampaignID,
				FormalRecoveryCompleted:   false,
				ReplayCoverageEstablished: false,
				FailureReasons:            []string{"cannot inspect SSE recovery evidence file"},
			}
		} else {
			rep.SSERecoveryEvidence, _ = ReconcileSSERecoveryEvidence(SSERecoveryEvidenceReconcileOptions{
				EvidenceDir:         dir,
				Identity:            *opts.SSERecoveryEvidenceIdentity,
				PublicKey:           opts.SSERecoveryEvidencePublicKey,
				Checkpoint:          cp,
				ExpectedSubscribers: cp.ExpectedSSEClients,
			})
		}
	}
	// Every verified continuity record must correspond to a real soak process restart recorded in the
	// checkpoint; a ledger with more process instances than restarts contains a forged or hidden process.
	if rep.SSERecoveryEvidence != nil && rep.SSERecoveryEvidence.SchemaVersion == state.SSERecoveryEvidenceSchemaV2 &&
		rep.SSERecoveryEvidence.ContinuityVerified > max(cp.ProcessStarts-1, 0) {
		rep.SSERecoveryEvidence.EvidenceValid = false
		rep.SSERecoveryEvidence.FailureReasons = append(rep.SSERecoveryEvidence.FailureReasons,
			fmt.Sprintf("ledger records %d process restart(s) but the checkpoint records %d", rep.SSERecoveryEvidence.ContinuityVerified, max(cp.ProcessStarts-1, 0)))
	}

	if cp.ExpectedSSEClients > 0 || opts.RequireSSECoverage || opts.SSECoverage != nil {
		rep.SSECoverageChecked = true
		rep.SSESubSuccess = cp.SSESubSuccess
		rep.SSESubFailures = cp.SSESubFailures
		rep.SSEEventsRecv = cp.SSEEventsRecv
		rep.SSEReplayEventsRecv = cp.SSEReplayEventsRecv
		rep.SSEUnknownOriginEvents = cp.SSEUnknownOriginEvents
		rep.SSEEventsDuringRecovery = cp.SSEEventsDuringRecovery
		rep.SSEOutstandingResync = cp.SSEOutstandingResync
		rep.SSEResyncRequests = cp.SSEResyncRequests
		rep.SSEResyncCompleted = cp.SSEResyncCompleted
		rep.SSERecoveryEvidenceMode = cp.SSERecoveryEvidenceMode
		rep.SSEPlannedReconnects = cp.SSEPlannedReconnects
		rep.SSEUnexpectedReconnects = cp.SSEUnexpectedReconnects
		var sseElapsed time.Duration
		if !cp.OfficialStartUTC.IsZero() && !cp.FinalWorkloadHeartbeatUTC.IsZero() {
			sseElapsed = cp.FinalWorkloadHeartbeatUTC.Sub(cp.OfficialStartUTC)
		}
		th := DefaultSSECoverageThresholds(cp.ExpectedSSEClients, cp.ExpectedTenants, sseElapsed, cp.MutationsCommitted)
		if custom := opts.SSECoverage; custom != nil {
			th.MinAuthenticatedSubscriptions = max(th.MinAuthenticatedSubscriptions, custom.MinAuthenticatedSubscriptions)
			th.MinDistinctSubscribersBound = max(th.MinDistinctSubscribersBound, custom.MinDistinctSubscribersBound)
			th.MinDistinctSubscribersDeliv = max(th.MinDistinctSubscribersDeliv, custom.MinDistinctSubscribersDeliv)
			th.MinDistinctTenantsDelivered = max(th.MinDistinctTenantsDelivered, custom.MinDistinctTenantsDelivered)
			th.MinValidEventsReceived = max(th.MinValidEventsReceived, custom.MinValidEventsReceived)
			th.MinPlannedReconnects = max(th.MinPlannedReconnects, custom.MinPlannedReconnects)
			th.RequireReplay = th.RequireReplay || custom.RequireReplay
			th.MaxMalformedEvents = min(th.MaxMalformedEvents, custom.MaxMalformedEvents)
		}
		sseReasons := EvaluateSSECoverageWithEvidence(cp, sseElapsed, th, rep.SSERecoveryEvidence)
		if len(sseReasons) == 0 {
			rep.SSECoveragePassed = true
		} else {
			rep.FailureReasons = append(rep.FailureReasons, sseReasons...)
		}
	}
	if cp.EmergencyStopped {
		rep.FailureReasons = append(rep.FailureReasons, fmt.Sprintf("emergency stop triggered: %s", cp.EmergencyStopReason))
	}
	if rep.Trends.SampleCount > 0 {
		if rep.Trends.HeapBaselineMiB <= 0 {
			rep.FailureReasons = append(rep.FailureReasons, "missing /api/ops/metrics runtime heap telemetry across collected samples")
		}
		if rep.Trends.PGMetricSamples == 0 {
			rep.FailureReasons = append(rep.FailureReasons, "missing PostgreSQL metrics telemetry across collected samples")
		}
		if rep.Trends.TelemetryCoveragePct < 95.0 {
			rep.FailureReasons = append(rep.FailureReasons, fmt.Sprintf("telemetry coverage %.2f%% < 95.0%%", rep.Trends.TelemetryCoveragePct))
		}
		if rep.Trends.MaxSampleGapSec > 300.0 {
			rep.FailureReasons = append(rep.FailureReasons, fmt.Sprintf("telemetry collection gap %.1fs > 300s ceiling", rep.Trends.MaxSampleGapSec))
		}
		if rep.Trends.WorkloadWindows > 0 && rep.Trends.WorkloadCoveragePct < 95.0 {
			rep.FailureReasons = append(rep.FailureReasons, fmt.Sprintf("active HTTP workload coverage %.2f%% < 95.0%% (idle worker cannot satisfy load continuity)", rep.Trends.WorkloadCoveragePct))
		}
		if rep.Trends.HeapDriftPct > 5.0 {
			rep.FailureReasons = append(rep.FailureReasons, fmt.Sprintf("sustained memory drift (%s) %.2f%% > 5.0%% criterion", rep.Trends.MemoryMetricUsed, rep.Trends.HeapDriftPct))
		}
		if rep.Trends.GoroutinesDriftPct > 25.0 {
			rep.FailureReasons = append(rep.FailureReasons, fmt.Sprintf("sustained goroutine growth %.2f%% > 25.0%% threshold", rep.Trends.GoroutinesDriftPct))
		}
	}

	// Diagnostic evidence is verdict-neutral. Only an explicit mandatory request
	// lets absent, invalid, incomplete or unresolved evidence withhold PASS.
	rep.SSERecoveryEvidenceRole = SSERecoveryEvidenceRoleDiagnostic
	if opts.RequireSSERecoveryEvidence {
		rep.SSERecoveryEvidenceRole = SSERecoveryEvidenceRoleMandatory
		missing, failures := mandatorySSERecoveryEvidenceReasons(rep.SSERecoveryEvidence)
		rep.MissingEvidence = append(rep.MissingEvidence, missing...)
		rep.FailureReasons = append(rep.FailureReasons, failures...)
	}

	if formal {
		verifyFormalProfile(rep, cp, manifestProfile, manifestCandidate, opts.SSERecoveryEvidenceIdentity)
	}

	switch {
	case len(rep.FailureReasons) > 0:
		rep.Verdict = "FAIL"
	case len(rep.MissingEvidence) > 0:
		rep.Verdict = "INCOMPLETE"
	default:
		rep.Verdict = "PASS"
	}

	return rep, nil
}

// AuditVerdict is the strictly read-only A11 operational certification verdict.
type AuditVerdict struct {
	AuditedAtUTC       string                `json:"auditedAtUtc"`
	AuditorRole        string                `json:"auditorRole"`
	EvidenceDir        string                `json:"evidenceDir"`
	CampaignMode       string                `json:"campaignMode,omitempty"`
	Verdict            string                `json:"verdict"` // W11-05_VERIFIED, PILOT_VERIFIED, PILOT_FAILED, PILOT_INCOMPLETE_EVIDENCE, W11-05_FAILED, W11-05_INCOMPLETE_EVIDENCE, DEV_NON_QUALIFYING
	ManifestVerified   bool                  `json:"manifestVerified"`
	ManifestMismatches []string              `json:"manifestMismatches,omitempty"`
	Dimensions         map[string]string     `json:"dimensions"` // VERIFIED, FAILED, NOT_VERIFIED
	Reconciliation     *ReconciliationReport `json:"reconciliation,omitempty"`
}

// AuditCampaign performs strictly read-only A11 independent examination of a frozen evidence directory.
func AuditCampaign(dir string, requiredHours float64) (*AuditVerdict, error) {
	return AuditCampaignWithOptions(dir, ReconcileOptions{RequiredHours: requiredHours})
}

// AuditCampaignWithOptions performs strictly read-only A11 independent examination with explicit
// campaign mode and exact duration bounds. Pilots NEVER emit W11-05_VERIFIED.
func AuditCampaignWithOptions(dir string, opts ReconcileOptions) (*AuditVerdict, error) {
	av := &AuditVerdict{
		AuditedAtUTC: time.Now().UTC().Format(time.RFC3339),
		AuditorRole:  "A11_INDEPENDENT_READ_ONLY_AUDITOR",
		EvidenceDir:  dir,
		Dimensions:   make(map[string]string),
	}

	verified, mismatches, _, err := state.VerifySHA256Manifest(dir)
	if err != nil {
		av.Dimensions["sha256_manifest"] = "NOT_VERIFIED"
	} else {
		av.ManifestVerified = verified
		av.ManifestMismatches = mismatches
		if verified {
			av.Dimensions["sha256_manifest"] = "VERIFIED"
		} else {
			av.Dimensions["sha256_manifest"] = "FAILED"
		}
	}

	rec, err := ReconcileWithOptions(dir, opts)
	if err != nil {
		return nil, err
	}
	av.Reconciliation = rec
	av.CampaignMode = rec.Mode

	if rec.CandidateFrozen && rec.DeployedBinaryVerified {
		av.Dimensions["candidate_provenance"] = "VERIFIED"
	} else {
		av.Dimensions["candidate_provenance"] = "NOT_VERIFIED"
	}
	if rec.IsolationPassed {
		av.Dimensions["staging_isolation"] = "VERIFIED"
	} else {
		av.Dimensions["staging_isolation"] = "FAILED"
	}
	if rec.ElapsedSeconds >= float64(rec.RequiredSeconds) && rec.RequiredSeconds > 0 && rec.DisqualifyingInterrupts == 0 && rec.Trends.ClockRegressions == 0 && rec.Trends.WorkloadCoveragePct >= 95.0 {
		av.Dimensions["timeline_and_workload"] = "VERIFIED"
	} else if rec.DisqualifyingInterrupts > 0 || rec.Trends.ClockRegressions > 0 {
		av.Dimensions["timeline_and_workload"] = "FAILED"
	} else {
		av.Dimensions["timeline_and_workload"] = "NOT_VERIFIED"
	}
	if rec.CrossTenantLeaks == 0 && rec.IntegrityViolations == 0 && rec.IntegrityChecksPassed > 0 && rec.IntegrityChecksFailed == 0 && (!rec.SSECoverageChecked || rec.SSECoveragePassed) {
		av.Dimensions["security_and_integrity"] = "VERIFIED"
	} else if rec.CrossTenantLeaks > 0 || rec.IntegrityViolations > 0 || rec.IntegrityChecksFailed > 0 || (rec.SSECoverageChecked && !rec.SSECoveragePassed) {
		av.Dimensions["security_and_integrity"] = "FAILED"
	} else {
		av.Dimensions["security_and_integrity"] = "NOT_VERIFIED"
	}
	if rec.BackupVerificationsOK > 0 && rec.BackupVerificationsFail == 0 {
		av.Dimensions["backup_and_restore"] = "VERIFIED"
	} else if rec.BackupVerificationsFail > 0 {
		av.Dimensions["backup_and_restore"] = "FAILED"
	} else {
		av.Dimensions["backup_and_restore"] = "NOT_VERIFIED"
	}

	if fp := rec.FormalProfile; fp != nil {
		switch {
		case fp.Tampered:
			av.Dimensions["qualification_profile"] = "FAILED"
		case fp.Bound && len(fp.Evaluated) == len(fp.Required):
			av.Dimensions["qualification_profile"] = "VERIFIED"
		default:
			av.Dimensions["qualification_profile"] = "NOT_VERIFIED"
		}
	}
	if rec.SSERecoveryEvidenceRole == SSERecoveryEvidenceRoleMandatory {
		switch r := rec.SSERecoveryEvidence; {
		case r != nil && r.EvidenceValid && r.Finalized && len(r.FailureReasons) == 0 && len(r.UnresolvedGenerations) == 0:
			av.Dimensions["sse_recovery_evidence"] = "VERIFIED"
		case r == nil || !r.EvidenceValid || !r.Finalized:
			av.Dimensions["sse_recovery_evidence"] = "NOT_VERIFIED"
		default:
			av.Dimensions["sse_recovery_evidence"] = "FAILED"
		}
	}

	switch {
	case rec.NonQualifyingDevMode || rec.Mode == "dev":
		av.Verdict = "DEV_NON_QUALIFYING"
	case rec.Mode == "pilot":
		switch {
		case len(av.ManifestMismatches) > 0 || rec.Verdict == "FAIL":
			av.Verdict = "PILOT_FAILED"
		case rec.Verdict == "INCOMPLETE" || !av.ManifestVerified:
			av.Verdict = "PILOT_INCOMPLETE_EVIDENCE"
		default:
			av.Verdict = "PILOT_VERIFIED"
		}
	default:
		switch {
		case len(av.ManifestMismatches) > 0 || rec.Verdict == "FAIL":
			av.Verdict = "W11-05_FAILED"
		case rec.Verdict == "INCOMPLETE" || !av.ManifestVerified || rec.RequiredSeconds < state.SoakRequiredSeconds || rec.ElapsedSeconds < float64(state.SoakRequiredSeconds):
			av.Verdict = "W11-05_INCOMPLETE_EVIDENCE"
		default:
			av.Verdict = "W11-05_VERIFIED"
		}
	}

	return av, nil
}

func loadTelemetrySamples(path string) ([]telemetry.Sample, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var out []telemetry.Sample
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var s telemetry.Sample
		if err := json.Unmarshal([]byte(line), &s); err != nil {
			return nil, fmt.Errorf("parse metrics.jsonl: %w", err)
		}
		out = append(out, s)
	}
	return out, sc.Err()
}

func loadWorkloadContinuity(path string, tm *TrendMetrics) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var w struct {
			Success int64 `json:"success"`
		}
		if err := json.Unmarshal([]byte(line), &w); err != nil {
			return fmt.Errorf("parse workload.jsonl: %w", err)
		}
		tm.WorkloadWindows++
		if w.Success > 0 {
			tm.ActiveWorkloadWindows++
		}
	}
	if err := sc.Err(); err != nil {
		return err
	}
	if tm.WorkloadWindows > 0 {
		tm.WorkloadCoveragePct = round2(float64(tm.ActiveWorkloadWindows) * 100.0 / float64(tm.WorkloadWindows))
	}
	return nil
}

func loadIntegrityChecks(path string) ([]IntegrityCheckReport, error) {
	f, err := os.Open(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	defer f.Close()
	var out []IntegrityCheckReport
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var ic IntegrityCheckReport
		if err := json.Unmarshal([]byte(line), &ic); err != nil {
			return nil, err
		}
		out = append(out, ic)
	}
	return out, sc.Err()
}

func computeTrends(samples []telemetry.Sample, elapsedHours float64) TrendMetrics {
	tm := TrendMetrics{
		SampleCount:            len(samples),
		ExpectedSamples:        max(int(math.Floor(elapsedHours*60.0)), 1),
		MinDiskFreePct:         100.0,
		ReplicationSlotsStatus: telemetry.StatusNotConfigured,
		LogicalWALStatus:       telemetry.StatusNotConfigured,
		StandbyStatus:          telemetry.StatusNotConfigured,
		MemoryMetricUsed:       "live_heap_post_gc",
	}
	tm.TelemetryCoveragePct = math.Min(100.0, math.Round(float64(tm.SampleCount)*100.0/float64(tm.ExpectedSamples)*100)/100)

	var liveHeaps, allocHeaps, rssVals, goros, hours []float64
	var prevTS time.Time
	for _, s := range samples {
		if ts, err := time.Parse(time.RFC3339, s.TimestampUTC); err == nil {
			if !prevTS.IsZero() {
				gap := ts.Sub(prevTS).Seconds()
				if gap < 0 {
					tm.ClockRegressions++
				} else if gap > tm.MaxSampleGapSec {
					tm.MaxSampleGapSec = round2(gap)
				}
			}
			prevTS = ts
		}
		if s.Host.DiskFreePct > 0 && s.Host.DiskFreePct < tm.MinDiskFreePct {
			tm.MinDiskFreePct = round2(s.Host.DiskFreePct)
		}
		if s.RuxbaseOps != nil {
			if s.RuxbaseOps.Runtime.LiveHeapBytes > 0 {
				liveHeaps = append(liveHeaps, float64(s.RuxbaseOps.Runtime.LiveHeapBytes)/(1024*1024))
			}
			allocHeaps = append(allocHeaps, float64(s.RuxbaseOps.Runtime.HeapAllocBytes)/(1024*1024))
			if s.RuxbaseOps.Runtime.RSSBytes > 0 {
				rssVals = append(rssVals, float64(s.RuxbaseOps.Runtime.RSSBytes)/(1024*1024))
			}
			goros = append(goros, float64(s.RuxbaseOps.Runtime.Goroutines))
			hours = append(hours, s.ElapsedSec/3600.0)
			if s.RuxbaseOps.DBPool.WaitCount > tm.MaxPoolWaitCount {
				tm.MaxPoolWaitCount = s.RuxbaseOps.DBPool.WaitCount
			}
		}
		if s.Postgres != nil {
			tm.PGMetricSamples++
			if s.Postgres.MaxRetainedWALBytes > tm.MaxRetainedWALBytes {
				tm.MaxRetainedWALBytes = s.Postgres.MaxRetainedWALBytes
			}
			if s.Postgres.ReplicationSlotsStatus != "" {
				tm.ReplicationSlotsStatus = s.Postgres.ReplicationSlotsStatus
			}
			if s.Postgres.LogicalWALStatus != "" {
				tm.LogicalWALStatus = s.Postgres.LogicalWALStatus
			}
			if s.Postgres.StandbyStatus != "" {
				tm.StandbyStatus = s.Postgres.StandbyStatus
			}
		}
	}

	heaps := liveHeaps
	if len(heaps) < len(allocHeaps) {
		// Fall back only for legacy snapshots without LiveHeapBytes
		heaps = allocHeaps
		tm.MemoryMetricUsed = "heap_alloc_fallback"
	}

	if len(heaps) >= 2 {
		// Discard initial startup warm-up (first 10% of samples, up to 15 samples)
		warm := min(max(len(heaps)/10, 0), 15)
		if len(heaps) < 10 {
			warm = 0
		}
		steady := heaps[warm:]
		steadyHours := hours[warm:]
		steadyGoros := goros[warm:]

		win := max(len(steady)/4, min(3, len(steady)/2))
		if win < 1 {
			win = 1
		}
		tm.HeapBaselineMiB = round2(avg(steady[:win]))
		tm.HeapFinalMiB = round2(avg(steady[len(steady)-win:]))
		if tm.HeapBaselineMiB > 0 {
			tm.HeapDriftPct = round2(((tm.HeapFinalMiB - tm.HeapBaselineMiB) / tm.HeapBaselineMiB) * 100.0)
		}
		tm.HeapSlopeMiBPerHour = round2(linearSlope(steadyHours, steady))

		tm.GoroutinesBaseline = round2(avg(steadyGoros[:win]))
		tm.GoroutinesFinal = round2(avg(steadyGoros[len(steadyGoros)-win:]))
		if tm.GoroutinesBaseline > 0 {
			tm.GoroutinesDriftPct = round2(((tm.GoroutinesFinal - tm.GoroutinesBaseline) / tm.GoroutinesBaseline) * 100.0)
		}
	}

	if len(rssVals) >= 6 {
		warm := min(len(rssVals)/10, 15)
		steady := rssVals[warm:]
		win := max(len(steady)/4, 3)
		tm.RSSBaselineMiB = round2(avg(steady[:win]))
		tm.RSSFinalMiB = round2(avg(steady[len(steady)-win:]))
		if tm.RSSBaselineMiB > 0 {
			tm.RSSDriftPct = round2(((tm.RSSFinalMiB - tm.RSSBaselineMiB) / tm.RSSBaselineMiB) * 100.0)
		}
	}
	return tm
}

func linearSlope(xs, ys []float64) float64 {
	n := float64(min(len(xs), len(ys)))
	if n < 2 {
		return 0
	}
	var sumX, sumY, sumXY, sumXX float64
	for i := range int(n) {
		sumX += xs[i]
		sumY += ys[i]
		sumXY += xs[i] * ys[i]
		sumXX += xs[i] * xs[i]
	}
	denom := n*sumXX - sumX*sumX
	if denom == 0 {
		return 0
	}
	return (n*sumXY - sumX*sumY) / denom
}

func loadInterruptions(path string) ([]state.InterruptionEvent, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var out []state.InterruptionEvent
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var iv state.InterruptionEvent
		if err := json.Unmarshal([]byte(line), &iv); err != nil {
			return nil, err
		}
		out = append(out, iv)
	}
	return out, sc.Err()
}

func countBackupResults(path, expectedCampaignID string) (int, int, string, []string, error) {
	f, err := os.Open(path)
	if err != nil {
		if os.IsNotExist(err) {
			return 0, 0, "", nil, nil
		}
		return 0, 0, "", nil, err
	}
	defer f.Close()
	var okCnt, failCnt int
	var lastScope string
	var details []string
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var rec state.BackupRecord
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			return okCnt, failCnt, lastScope, details, fmt.Errorf("parse backups.jsonl: %w", err)
		}
		if expectedCampaignID != "" && rec.CampaignID != "" && rec.CampaignID != expectedCampaignID {
			return okCnt, failCnt, lastScope, details, fmt.Errorf("backup campaign ID mismatch: got %q want %q", rec.CampaignID, expectedCampaignID)
		}
		if rec.RecoveryScope != "" {
			lastScope = rec.RecoveryScope
		} else if rec.DatabaseRestored && !rec.StoragePayloadsRestored {
			lastScope = "DATABASE_AND_STORAGE_METADATA_ONLY_EXCLUDES_OBJECT_PAYLOADS"
		}
		if vErr := rec.ValidateComplete(); vErr == nil {
			okCnt++
		} else {
			failCnt++
			if len(details) < 5 {
				details = append(details, vErr.Error())
			}
		}
	}
	return okCnt, failCnt, lastScope, details, sc.Err()
}

type faultResult struct {
	Drill  string `json:"drill"`
	Passed bool   `json:"passed"`
	Detail string `json:"detail"`
}

func loadFaultResults(path string) ([]faultResult, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var out []faultResult
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var fr faultResult
		if err := json.Unmarshal([]byte(line), &fr); err != nil {
			return nil, fmt.Errorf("parse faults.jsonl: %w", err)
		}
		if fr.Drill != "" {
			out = append(out, fr)
		}
	}
	return out, sc.Err()
}

func avg(xs []float64) float64 {
	if len(xs) == 0 {
		return 0
	}
	var sum float64
	for _, x := range xs {
		sum += x
	}
	return sum / float64(len(xs))
}

func round2(v float64) float64 { return math.Round(v*100) / 100 }

func contains(xs []string, target string) bool {
	for _, x := range xs {
		if x == target {
			return true
		}
	}
	return false
}
