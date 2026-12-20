// Package sseevidence supplies the independent inputs of formal SSE recovery evidence to the soak
// SSEPool: the server's qualification observation of a connection, the journal inventory read
// directly from PostgreSQL, the authorization facts of the journal rows, and the independently read
// authorized end state. None of them is derived from the SSE stream or the REST listing being verified.
package sseevidence

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/AbdullahZaher/ruxbase/bench/soak/internal/recovery"
)

const (
	maxObservationBytes = 8 << 20
	maxJournalRows      = 200000
	closeWait           = 15 * time.Second
)

// Source reads the independent evidence inputs. It needs read access to the application database
// (the soak --db role) and the superuser token for the qualification observer endpoint.
type Source struct {
	baseURL    string
	superToken func() string
	client     *http.Client
	db         *pgxpool.Pool
	collection string // soak_items collection name

	mu       sync.Mutex
	tokenKey map[string]string // principal -> user tokenKey first observed
}

// New builds a Source. superToken is evaluated per request so a refreshed token is used.
func New(baseURL string, superToken func() string, client *http.Client, db *pgxpool.Pool, collection string) (*Source, error) {
	u, err := url.Parse(baseURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil {
		return nil, errors.New("invalid evidence source base URL")
	}
	if superToken == nil || client == nil || db == nil || collection == "" {
		return nil, errors.New("evidence source requires a token, client, database and collection")
	}
	return &Source{baseURL: strings.TrimRight(baseURL, "/"), superToken: superToken, client: client, db: db, collection: collection, tokenKey: map[string]string{}}, nil
}

// Observation returns the server's observation of a connection once it is closed.
func (s *Source) Observation(ctx context.Context, clientID string) (recovery.Observation, error) {
	if clientID == "" || strings.ContainsAny(clientID, "/?#") {
		return recovery.Observation{}, errors.New("invalid client id")
	}
	ctx, cancel := context.WithTimeout(ctx, closeWait)
	defer cancel()
	for {
		obs, err := s.fetchObservation(ctx, clientID)
		if err == nil && obs.Closed {
			return obs, nil
		}
		select {
		case <-ctx.Done():
			if err == nil {
				err = errors.New("the connection was not observed as closed")
			}
			return recovery.Observation{}, err
		case <-time.After(100 * time.Millisecond):
		}
	}
}

func (s *Source) fetchObservation(ctx context.Context, clientID string) (recovery.Observation, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.baseURL+"/api/realtime/qualification/connections/"+url.PathEscape(clientID), nil)
	if err != nil {
		return recovery.Observation{}, err
	}
	req.Header.Set("Authorization", s.superToken())
	// Never follow redirects carrying the qualification superuser credential.
	client := *s.client
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := client.Do(req)
	if err != nil {
		return recovery.Observation{}, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxObservationBytes+1))
	if err != nil || len(raw) > maxObservationBytes || resp.StatusCode != http.StatusOK {
		return recovery.Observation{}, fmt.Errorf("observation unavailable (status %d)", resp.StatusCode)
	}
	var obs recovery.Observation
	if err := json.Unmarshal(raw, &obs); err != nil {
		return recovery.Observation{}, err
	}
	if obs.Version != 1 || obs.ClientID != clientID {
		return recovery.Observation{}, errors.New("observation identity or version mismatch")
	}
	return obs, nil
}

// Journal reads the retained hooks journal through to (inclusive), in commit-safe order,
// with both supplied bounds verified in the same read-only snapshot. Reading the retained
// prefix supports replay cursors preceding the bind, without a wall-clock cutoff that
// could omit commit-inverted rows. The authorization facts of each row are for the
// principal's tenant: a row is allowed when its record (or, for a deleted record, the snapshot of its
// delete row) belongs to the tenant. The facts come from the database, not from the server's rules.
func (s *Source) Journal(ctx context.Context, tenantID string, from, to recovery.ObsJournalPosition) ([]recovery.JournalRow, func(recovery.JournalRow) recovery.Authz, error) {
	// The facts of a record that was deleted just before the read can be incomplete until its delete
	// row is visible; re-read a few times before reporting them unknown (the caller fails closed then).
	for attempt := 0; ; attempt++ {
		rows, authz, err := s.journalOnce(ctx, tenantID, from, to)
		if err != nil || attempt >= 6 {
			return rows, authz, err
		}
		unknown := false
		for _, r := range rows {
			unknown = unknown || !authz(r).Known
		}
		if !unknown {
			return rows, authz, nil
		}
		select {
		case <-ctx.Done():
			return rows, authz, nil
		case <-time.After(250 * time.Millisecond):
		}
	}
}

func (s *Source) journalOnce(ctx context.Context, tenantID string, from, to recovery.ObsJournalPosition) ([]recovery.JournalRow, func(recovery.JournalRow) recovery.Authz, error) {
	if from.Empty || to.Empty || from.ID == "" || to.ID == "" || from.Created == "" || to.Created == "" || from.Xid == "" || to.Xid == "" {
		return nil, nil, errors.New("journal bounds unavailable")
	}
	// A retention race between the bound check and inventory query must not
	// silently replace an absent anchor with a timestamp estimate.
	tx, err := s.db.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var fromFound, toFound, ordered bool
	if err := tx.QueryRow(ctx, `
		SELECT
			EXISTS (SELECT 1 FROM public._realtime_events lo
				WHERE lo.id = $1 AND lo.created = $2::timestamptz AND lo.commit_xid = $3::text::xid8),
			EXISTS (SELECT 1 FROM public._realtime_events hi
				WHERE hi.id = $4 AND hi.created = $5::timestamptz AND hi.commit_xid = $6::text::xid8),
			($3::text::xid8, $2::timestamptz, $1::text COLLATE "C") <= ($6::text::xid8, $5::timestamptz, $4::text COLLATE "C")`,
		from.ID, from.Created, from.Xid, to.ID, to.Created, to.Xid).Scan(&fromFound, &toFound, &ordered); err != nil {
		return nil, nil, fmt.Errorf("verify journal anchors: %w", err)
	}
	if !fromFound || !toFound || !ordered {
		detail := ""
		if !fromFound {
			detail = s.anchorDetail(ctx, tx, from.ID)
		}
		return nil, nil, fmt.Errorf("journal anchor missing, mismatched or reversed (from found=%t, to found=%t, ordered=%t)%s", fromFound, toFound, ordered, detail)
	}
	rows, err := tx.Query(ctx, `
		WITH up AS (
			SELECT commit_xid, created, id FROM public._realtime_events WHERE id = $2
		)
		SELECT e.created::text, e.commit_xid::text, e.id, e.collection_id, e.record_id, e.op,
		       coalesce(i.tenant_id, d.tenant, '') AS tenant, (i.id IS NULL) AS gone
		FROM public._realtime_events e
		JOIN public._collections c ON c.id = e.collection_id AND c.name = $1
		LEFT JOIN LATERAL (SELECT tenant_id, id FROM public.`+pgx.Identifier{s.collection}.Sanitize()+` WHERE id = e.record_id) i ON true
		LEFT JOIN LATERAL (
			SELECT x.snapshot->>'tenant_id' AS tenant FROM public._realtime_events x
			WHERE x.record_id = e.record_id AND x.op = 'delete' AND x.snapshot IS NOT NULL ORDER BY x.created LIMIT 1
		) d ON i.id IS NULL
		WHERE e.source = 'hooks'
		  AND (e.commit_xid, e.created, e.id COLLATE "C") <= (SELECT commit_xid, created, id COLLATE "C" FROM up)
		ORDER BY e.commit_xid, e.created, e.id COLLATE "C"
		LIMIT $3`, s.collection, to.ID, maxJournalRows+1)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	var out []recovery.JournalRow
	facts := map[string]recovery.Authz{}
	for rows.Next() {
		var r recovery.JournalRow
		var tenant string
		var gone bool
		if err := rows.Scan(&r.Created, &r.Xid, &r.ID, &r.CollectionID, &r.RecordID, &r.Op, &tenant, &gone); err != nil {
			return nil, nil, err
		}
		facts[r.ID] = recovery.Authz{Known: tenant != "", Allowed: tenant == tenantID, RecordGone: gone}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}
	if len(out) > maxJournalRows {
		return nil, nil, errors.New("journal inventory exceeds the bound")
	}
	rows.Close()
	if err := tx.Commit(ctx); err != nil {
		return nil, nil, err
	}
	return out, func(r recovery.JournalRow) recovery.Authz { return facts[r.ID] }, nil
}

// AuthorizedState reads the tenant's records directly from the database.
func (s *Source) AuthorizedState(ctx context.Context, tenantID string) (map[string]recovery.RecordVersion, error) {
	table := pgx.Identifier{s.collection}.Sanitize()
	rows, err := s.db.Query(ctx, `SELECT id,
		to_char(updated::timestamptz AT TIME ZONE 'UTC', 'YYYY-MM-DD HH24:MI:SS.MS') || 'Z',
		amount::float8, attachment::text, body, category, checksum, op_id, owner, seq::float8, tenant_id, title
		FROM public.`+table+` WHERE tenant_id = $1 ORDER BY id LIMIT $2`, tenantID, maxJournalRows+1)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]recovery.RecordVersion{}
	for rows.Next() {
		var id, updated string
		var amount, seq *float64
		var attachment, body, category, checksum, opID, owner, tenant, title *string
		if err := rows.Scan(&id, &updated, &amount, &attachment, &body, &category, &checksum, &opID, &owner, &seq, &tenant, &title); err != nil {
			return nil, err
		}
		fields := map[string]any{}
		put := func(k string, v *string) {
			if v != nil {
				fields[k] = *v
			}
		}
		put("attachment", attachment)
		put("body", body)
		put("category", category)
		put("checksum", checksum)
		put("op_id", opID)
		put("owner", owner)
		put("tenant_id", tenant)
		put("title", title)
		if amount != nil {
			fields["amount"] = *amount
		}
		if seq != nil {
			fields["seq"] = *seq
		}
		out[id] = recovery.RecordVersion{Version: updated, Digest: recovery.RecordDigest(fields)}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(out) > maxJournalRows {
		return nil, errors.New("authorized state exceeds the bound")
	}
	return out, nil
}

// AuthorizedAtEnd reports whether the principal's membership is active in the tenant and its
// credential has not been rotated since the source first observed it.
func (s *Source) AuthorizedAtEnd(ctx context.Context, principalID, tenantID string) (bool, error) {
	var active bool
	var tokenKey string
	err := s.db.QueryRow(ctx, `
		SELECT EXISTS (SELECT 1 FROM public._tenant_memberships m JOIN public._tenants t ON t.id = m.tenant_id
		               WHERE m.user_id = $1 AND m.tenant_id = $2 AND m.status = 'active' AND t.status = 'active'),
		       coalesce((SELECT "tokenKey" FROM public.users WHERE id = $1), '')`, principalID, tenantID).Scan(&active, &tokenKey)
	if err != nil {
		return false, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	first, seen := s.tokenKey[principalID]
	if !seen {
		s.tokenKey[principalID] = tokenKey
		first = tokenKey
	}
	return active && tokenKey != "" && tokenKey == first, nil
}

// Prime records the current credential state of a principal (call at pool start, before any
// rotation can be attributed to the run).
func (s *Source) Prime(ctx context.Context, principalID, tenantID string) error {
	_, err := s.AuthorizedAtEnd(ctx, principalID, tenantID)
	return err
}

// Head returns the greatest resolved hooks journal position.
func (s *Source) Head(ctx context.Context) (recovery.ObsJournalPosition, error) {
	var pos recovery.ObsJournalPosition
	err := s.db.QueryRow(ctx, `
		WITH snap AS (SELECT pg_snapshot_xmin(pg_current_snapshot()) AS horizon)
		SELECT e.created::text, e.id, e.commit_xid::text FROM public._realtime_events e, snap
		WHERE e.source = 'hooks' AND e.commit_xid < snap.horizon
		ORDER BY e.commit_xid DESC, e.created DESC, e.id COLLATE "C" DESC LIMIT 1`).Scan(&pos.Created, &pos.ID, &pos.Xid)
	if errors.Is(err, pgx.ErrNoRows) {
		return recovery.ObsJournalPosition{Empty: true}, nil
	}
	return pos, err
}

// anchorDetail describes a start anchor that did not match, for diagnosis: whether its id still exists
// with other stored values, and whether a replay gap covers its position. It reads only journal metadata.
func (s *Source) anchorDetail(ctx context.Context, tx pgx.Tx, id string) string {
	var created, xid string
	var byID bool
	if err := tx.QueryRow(ctx, `SELECT e.created::text, e.commit_xid::text FROM public._realtime_events e WHERE e.id = $1 LIMIT 1`, id).Scan(&created, &xid); err == nil {
		byID = true
	}
	var gaps int
	_ = tx.QueryRow(ctx, `SELECT count(*) FROM public._realtime_replay_gaps`).Scan(&gaps)
	return fmt.Sprintf(" [anchor id present=%t stored created=%q stored xid=%q replay gaps=%d]", byID, created, xid, gaps)
}
