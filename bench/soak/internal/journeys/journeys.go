// Package journeys implements realistic customer journeys (Journeys A–H)
// for the Ruxbase W11-05 168-hour staging soak, combining open-loop arrival pacing
// (preventing coordinated omission) with stateful closed-loop journeys and
// persistent SSE realtime subscriptions.
package journeys

import (
	"bufio"
	"bytes"
	"context"
	cryptorand "crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"math"
	"math/rand/v2"
	"mime/multipart"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/AbdullahZaher/ruxbase/bench/soak/internal/recovery"
	"github.com/AbdullahZaher/ruxbase/bench/soak/internal/state"
	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	SoakItemsCollection   = "soak_items"
	SoakVectorsCollection = "soak_vectors"
	DefaultTenantCount    = 12
	UsersPerTenant        = 2
	SyntheticUserPassword = "SoakSyntheticUser!2026"
)

// SyntheticUser represents an authenticated synthetic tenant user with verified active membership.
type SyntheticUser struct {
	TenantID   string `json:"tenantId"`
	TenantSlug string `json:"tenantSlug,omitempty"`
	UserID     string `json:"userId"`
	Email      string `json:"email"`
	Password   string `json:"password"`
	Token      string `json:"token"`
}

// Fixtures holds active staging synthetic tenant/user tokens and seed record IDs.
type Fixtures struct {
	mu             sync.RWMutex
	SuperuserEmail string            `json:"superuserEmail"`
	SuperuserPass  string            `json:"-"`
	SuperuserToken string            `json:"-"`
	TenantIDs      []string          `json:"tenantIds,omitempty"`
	Users          []SyntheticUser   `json:"users"`
	SeedIDsByTen   map[string]string `json:"seedIdsByTenant"`
	VectorDims     int               `json:"vectorDims"`
}

// TenantMembershipProvisioner provisions canonical organizational tenants and active memberships
// via Ruxbase's core IAM domain services (implemented directly by core.App).
type TenantMembershipProvisioner interface {
	EnsureIAMSystemTables() error
	GetTenant(idOrSlug string) (*core.Tenant, error)
	CreateTenant(name, slug string) (*core.Tenant, error)
	AddTenantMember(tenantId, userId, role string) (*core.TenantMembership, error)
	GetTenantMembership(tenantId, userId string) (*core.TenantMembership, error)
}

// NewCoreTenantProvisioner opens a lightweight bootstrapped core.BaseApp against the staging
// restricted ruxbase_app DSN to provision canonical tenants and memberships without bypassing IAM.
func NewCoreTenantProvisioner(dbURL, dataDir string) (TenantMembershipProvisioner, func(), error) {
	if strings.TrimSpace(dbURL) == "" {
		return nil, nil, errors.New("database URL is required for canonical tenant membership provisioning")
	}
	app := core.NewBaseApp(core.BaseAppConfig{
		DatabaseURL:      dbURL,
		DataDir:          dataDir,
		DataMaxOpenConns: 4,
		AuxMaxOpenConns:  2,
	})
	if err := app.Bootstrap(); err != nil {
		return nil, nil, fmt.Errorf("bootstrap core IAM provisioner: %w", err)
	}
	cleanup := func() {
		_ = app.ClearBootstrap()
	}
	return app, cleanup, nil
}

// OpKind categorizes every executed customer operation.
type OpKind string

const (
	OpAuthLifecycle   OpKind = "journey_a_auth"
	OpCRUDRead        OpKind = "journey_b_crud_read"
	OpCRUDWrite       OpKind = "journey_b_crud_write"
	OpCRUDUpdate      OpKind = "journey_b_crud_update"
	OpCRUDDelete      OpKind = "journey_b_crud_delete"
	OpCrossTenantDeny OpKind = "journey_c_rls_negative"
	OpRealtimeSync    OpKind = "journey_d_realtime_sync"
	OpFileUpload      OpKind = "journey_f_file_upload"
	OpDBQuerySearch   OpKind = "journey_g_db_query"
	OpVectorSearch    OpKind = "journey_g_vector_search"
)

// OpOutcome distinguishes HTTP requests, mutations, journeys, no-ops, and failure attribution.
type OpOutcome struct {
	Kind                OpKind
	StatusCode          int
	Latency             time.Duration
	HTTPAttempted       int
	HTTPSucceeded       int
	MutationsAttempted  int
	MutationsCommitted  int
	NoOpSkipped         int
	AppFailure          bool
	GenFailure          bool
	LedgerPersistErr    bool
	Timeout             bool
	TransportErr        bool
	ExpectedAuthDenial  bool
	ExpectedAuthDenials int
	CrossTenantChk      bool
	CrossTenantLk       bool
	Leak                *state.LeakEvidence
	IntegrityErr        bool
	Err                 error
}

// ClassifyHTTPErrorClass categorizes an operation outcome into a distinct HTTP/transport/security class.
// Expected negative-test authorization denials are separated as "expected_auth_denial" and are
// NEVER counted as unexpected application 4xx defects.
func ClassifyHTTPErrorClass(out OpOutcome) string {
	if out.Timeout {
		return "timeout"
	}
	if out.TransportErr {
		return "transport"
	}
	if out.GenFailure {
		return "gen_failure"
	}
	if out.ExpectedAuthDenial && !out.AppFailure && !out.CrossTenantLk && !out.IntegrityErr && out.Err == nil {
		return "expected_auth_denial"
	}
	if out.StatusCode == http.StatusTooManyRequests {
		return "429"
	}
	if out.StatusCode >= 500 && out.StatusCode < 600 {
		return "5xx"
	}
	if out.StatusCode == http.StatusUnauthorized || out.StatusCode == http.StatusForbidden {
		if out.AppFailure || out.Err != nil {
			return "unexpected_auth_4xx"
		}
	}
	if out.StatusCode >= 400 && out.StatusCode < 500 {
		if out.AppFailure || out.Err != nil {
			return "unexpected_client_4xx"
		}
	}
	if out.AppFailure {
		return "app_other"
	}
	return ""
}

// CanonicalRecordChecksum defines the single canonical SHA-256 checksum across both
// record creation and record updates: sha256(opID + "|" + title).
func CanonicalRecordChecksum(opID, title string) string {
	return sha256Hex(opID + "|" + title)
}

// NewHTTPClient returns a tuned HTTP client for sustained 7-day load generation.
func NewHTTPClient(timeout time.Duration) *http.Client {
	if timeout <= 0 {
		timeout = 15 * time.Second
	}
	dialer := &net.Dialer{
		Timeout:   5 * time.Second,
		KeepAlive: 30 * time.Second,
	}
	tr := &http.Transport{
		DialContext:         dialer.DialContext,
		MaxIdleConns:        512,
		MaxIdleConnsPerHost: 512,
		IdleConnTimeout:     90 * time.Second,
		TLSHandshakeTimeout: 5 * time.Second,
		ForceAttemptHTTP2:   false,
	}
	return &http.Client{
		Transport: tr,
		Timeout:   timeout,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

// DoJSON sends a JSON HTTP request and returns status code and response body.
func DoJSON(ctx context.Context, client *http.Client, method, target, token string, body any) (int, []byte, error) {
	var rdr io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return 0, nil, err
		}
		rdr = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, target, rdr)
	if err != nil {
		return 0, nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", token)
	}
	resp, err := client.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	return resp.StatusCode, raw, err
}

// AuthSuperuser authenticates the staging superuser for ops/setup APIs.
func AuthSuperuser(ctx context.Context, client *http.Client, baseURL, email, password string) (string, error) {
	status, raw, err := DoJSON(ctx, client, http.MethodPost, strings.TrimRight(baseURL, "/")+"/api/collections/_superusers/auth-with-password", "", map[string]string{
		"identity": email,
		"password": password,
	})
	if err != nil || status != http.StatusOK {
		return "", fmt.Errorf("superuser auth failed: status=%d err=%v", status, err)
	}
	var resp struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil || resp.Token == "" {
		return "", fmt.Errorf("decode superuser token: %w", err)
	}
	return resp.Token, nil
}

// EnsureFixtures idempotently creates the staging synthetic collections, canonical tenants,
// active tenant memberships, synthetic users, and seed records without wiping prior campaign data.
// It fails closed if provisioner is nil or if any canonical tenant/membership reconciliation fails.
func EnsureFixtures(ctx context.Context, client *http.Client, baseURL, superEmail, superPass string, tenantCount int, provisioner TenantMembershipProvisioner) (*Fixtures, error) {
	baseURL = strings.TrimRight(baseURL, "/")
	if tenantCount <= 0 {
		tenantCount = DefaultTenantCount
	}
	if provisioner == nil {
		return nil, errors.New("tenant membership provisioner is required to create canonical active tenant memberships")
	}
	if err := provisioner.EnsureIAMSystemTables(); err != nil {
		return nil, fmt.Errorf("ensure IAM system tables: %w", err)
	}
	token, err := AuthSuperuser(ctx, client, baseURL, superEmail, superPass)
	if err != nil {
		return nil, err
	}

	// 1. Ensure tenant_id field exists on users collection
	st, raw, err := DoJSON(ctx, client, http.MethodGet, baseURL+"/api/collections/users", token, nil)
	if err != nil || st != http.StatusOK {
		return nil, fmt.Errorf("get users collection: status=%d err=%v", st, err)
	}
	var usersCol map[string]any
	if err := json.Unmarshal(raw, &usersCol); err != nil {
		return nil, err
	}
	fields, _ := usersCol["fields"].([]any)
	hasTenant := false
	for _, f := range fields {
		if fm, ok := f.(map[string]any); ok && fm["name"] == "tenant_id" {
			hasTenant = true
			break
		}
	}
	if !hasTenant {
		fields = append(fields, map[string]any{
			"name":     "tenant_id",
			"type":     "text",
			"required": false,
		})
		st, _, err = DoJSON(ctx, client, http.MethodPatch, baseURL+"/api/collections/users", token, map[string]any{
			"fields": fields,
		})
		if err != nil || st != http.StatusOK {
			return nil, fmt.Errorf("patch users collection with tenant_id: status=%d err=%v", st, err)
		}
	}

	// 2. Ensure soak_items multi-tenant RLS collection exists
	rlsRule := "tenant_id = @request.auth.tenant_id"
	createRule := `@request.auth.id != "" && tenant_id = @request.auth.tenant_id`
	st, _, _ = DoJSON(ctx, client, http.MethodGet, baseURL+"/api/collections/"+SoakItemsCollection, token, nil)
	if st != http.StatusOK {
		st, body, err := DoJSON(ctx, client, http.MethodPost, baseURL+"/api/collections", token, map[string]any{
			"name":       SoakItemsCollection,
			"type":       "base",
			"listRule":   rlsRule,
			"viewRule":   rlsRule,
			"createRule": createRule,
			"updateRule": rlsRule,
			"deleteRule": rlsRule,
			"fields": []map[string]any{
				{"name": "tenant_id", "type": "text", "required": true},
				{"name": "owner", "type": "text"},
				{"name": "op_id", "type": "text"},
				{"name": "category", "type": "text"},
				{"name": "seq", "type": "number"},
				{"name": "amount", "type": "number"},
				{"name": "title", "type": "text"},
				{"name": "body", "type": "text"},
				{"name": "checksum", "type": "text"},
				{"name": "attachment", "type": "file", "maxSelect": 1, "maxSize": 10 * 1024 * 1024},
				{"name": "created", "type": "autodate", "onCreate": true},
				{"name": "updated", "type": "autodate", "onCreate": true, "onUpdate": true},
			},
			"indexes": []string{
				"CREATE INDEX idx_soak_items_tenant_seq ON soak_items (tenant_id, seq DESC)",
				"CREATE INDEX idx_soak_items_tenant_cat ON soak_items (tenant_id, category)",
				"CREATE INDEX idx_soak_items_tenant_updated ON soak_items (tenant_id, updated ASC)",
				"CREATE INDEX idx_soak_items_op_id ON soak_items (op_id)",
			},
		})
		if err != nil || st != http.StatusOK {
			return nil, fmt.Errorf("create %s: status=%d err=%v body=%s", SoakItemsCollection, st, err, string(body))
		}
	}

	// 3. Ensure soak_vectors pgvector collection exists (128-dim cosine)
	const vecDims = 128
	st, _, _ = DoJSON(ctx, client, http.MethodGet, baseURL+"/api/collections/"+SoakVectorsCollection, token, nil)
	if st != http.StatusOK {
		st, body, err := DoJSON(ctx, client, http.MethodPost, baseURL+"/api/collections", token, map[string]any{
			"name":       SoakVectorsCollection,
			"type":       "base",
			"listRule":   rlsRule,
			"viewRule":   rlsRule,
			"createRule": createRule,
			"updateRule": rlsRule,
			"deleteRule": rlsRule,
			"fields": []map[string]any{
				{"name": "tenant_id", "type": "text", "required": true},
				{"name": "label", "type": "text"},
				{"name": "embedding", "type": "vector", "dimensions": vecDims, "metric": "cosine", "index": true},
			},
			"indexes": []string{
				"CREATE INDEX idx_soak_vectors_tenant ON soak_vectors (tenant_id)",
			},
		})
		if err != nil || st != http.StatusOK {
			return nil, fmt.Errorf("create %s: status=%d err=%v body=%s", SoakVectorsCollection, st, err, string(body))
		}
	}

	// 4. Create canonical tenants, synthetic multi-tenant users, and active tenant memberships
	tenantIDs := make([]string, 0, tenantCount)
	users := make([]SyntheticUser, 0, tenantCount*UsersPerTenant)
	seedIDs := make(map[string]string, tenantCount)
	for t := range tenantCount {
		slug := fmt.Sprintf("soak_tenant_%02d", t)
		tenantName := fmt.Sprintf("Soak Tenant %02d", t)
		tenant, tErr := provisioner.GetTenant(slug)
		if errors.Is(tErr, core.ErrTenantNotFound) {
			tenant, tErr = provisioner.CreateTenant(tenantName, slug)
		}
		if tErr != nil || tenant == nil || tenant.Id == "" {
			return nil, fmt.Errorf("provision canonical tenant %s: %w", slug, tErr)
		}
		if tenant.Status != core.TenantStatusActive {
			return nil, fmt.Errorf("canonical tenant %s (%s) is not active (status=%s)", slug, tenant.Id, tenant.Status)
		}
		tid := tenant.Id
		tenantIDs = append(tenantIDs, tid)

		for u := range UsersPerTenant {
			email := fmt.Sprintf("soak_t%02d_u%02d@staging.invalid", t, u)
			stCreate, bodyCreate, errCreate := DoJSON(ctx, client, http.MethodPost, baseURL+"/api/collections/users/records", token, map[string]any{
				"email":           email,
				"password":        SyntheticUserPassword,
				"passwordConfirm": SyntheticUserPassword,
				"verified":        true,
				"tenant_id":       tid,
			})
			if errCreate != nil {
				return nil, fmt.Errorf("create synthetic user %s: %w", email, errCreate)
			}
			if stCreate != http.StatusOK && !strings.Contains(string(bodyCreate), "validation_not_unique") {
				return nil, fmt.Errorf("create synthetic user %s: status=%d body=%s", email, stCreate, string(bodyCreate))
			}

			authUser := func() (string, string, string, error) {
				st, body, err := DoJSON(ctx, client, http.MethodPost, baseURL+"/api/collections/users/auth-with-password", "", map[string]string{
					"identity": email,
					"password": SyntheticUserPassword,
				})
				if err != nil || st != http.StatusOK {
					return "", "", "", fmt.Errorf("auth synthetic user %s: status=%d err=%v", email, st, err)
				}
				var resp struct {
					Token  string `json:"token"`
					Record struct {
						ID       string `json:"id"`
						TenantID string `json:"tenant_id"`
					} `json:"record"`
				}
				if err := json.Unmarshal(body, &resp); err != nil || resp.Token == "" || resp.Record.ID == "" {
					return "", "", "", fmt.Errorf("decode user %s auth response: %w", email, err)
				}
				return resp.Token, resp.Record.ID, resp.Record.TenantID, nil
			}

			userToken, userID, currentTenantID, err := authUser()
			if err != nil {
				return nil, err
			}
			if currentTenantID != tid {
				stPatch, bodyPatch, errPatch := DoJSON(ctx, client, http.MethodPatch, baseURL+"/api/collections/users/records/"+userID, token, map[string]any{
					"tenant_id": tid,
				})
				if errPatch != nil || stPatch != http.StatusOK {
					return nil, fmt.Errorf("reconcile tenant_id for synthetic user %s (%s): status=%d err=%v body=%s", email, userID, stPatch, errPatch, string(bodyPatch))
				}
				// Re-authenticate after identity reconciliation so credentials and record state match canonical tenant ID.
				userToken, userID, currentTenantID, err = authUser()
				if err != nil {
					return nil, fmt.Errorf("re-authenticate reconciled user %s: %w", email, err)
				}
				if currentTenantID != tid {
					return nil, fmt.Errorf("user %s (%s) tenant_id reconciliation mismatch: got %q want %q", email, userID, currentTenantID, tid)
				}
			}

			// Idempotently provision and verify active canonical tenant membership (required by Realtime /api/realtime).
			mem, mErr := provisioner.GetTenantMembership(tid, userID)
			if errors.Is(mErr, core.ErrMembershipNotFound) {
				mem, mErr = provisioner.AddTenantMember(tid, userID, core.RoleMember)
			}
			if mErr != nil || mem == nil {
				return nil, fmt.Errorf("provision active tenant membership for user %s (%s) in tenant %s (%s): %w", email, userID, slug, tid, mErr)
			}
			if mem.TenantId != tid || mem.UserId != userID || mem.Status != core.MembershipStatusActive {
				return nil, fmt.Errorf("invalid tenant membership for user %s (%s) in tenant %s (%s): got tenant=%q user=%q status=%q",
					email, userID, slug, tid, mem.TenantId, mem.UserId, mem.Status)
			}
			// Re-verify persisted membership through canonical GetTenantMembership lookup.
			verifiedMem, vErr := provisioner.GetTenantMembership(tid, userID)
			if vErr != nil || verifiedMem == nil || verifiedMem.Status != core.MembershipStatusActive {
				return nil, fmt.Errorf("verify persisted active membership for user %s (%s) in tenant %s: %w", email, userID, tid, vErr)
			}

			users = append(users, SyntheticUser{
				TenantID:   tid,
				TenantSlug: slug,
				UserID:     userID,
				Email:      email,
				Password:   SyntheticUserPassword,
				Token:      userToken,
			})
		}

		// Ensure at least one baseline record per tenant for negative cross-tenant tests
		primary := users[len(users)-UsersPerTenant]
		st, body, err := DoJSON(ctx, client, http.MethodGet, baseURL+"/api/collections/"+SoakItemsCollection+"/records?perPage=1", primary.Token, nil)
		if err == nil && st == http.StatusOK {
			var lr struct {
				Items []struct {
					ID string `json:"id"`
				} `json:"items"`
			}
			if json.Unmarshal(body, &lr) == nil && len(lr.Items) > 0 {
				seedIDs[tid] = lr.Items[0].ID
			}
		}
		if seedIDs[tid] == "" {
			seedOp := fmt.Sprintf("seed-%s", tid)
			seedTitle := fmt.Sprintf("Baseline Seed %s", slug)
			st, body, err := DoJSON(ctx, client, http.MethodPost, baseURL+"/api/collections/"+SoakItemsCollection+"/records", primary.Token, map[string]any{
				"tenant_id": tid,
				"owner":     primary.UserID,
				"op_id":     seedOp,
				"category":  "cat_seed",
				"seq":       1,
				"amount":    10.5,
				"title":     seedTitle,
				"body":      "Synthetic staging seed record",
				"checksum":  CanonicalRecordChecksum(seedOp, seedTitle),
			})
			if err != nil || st != http.StatusOK {
				return nil, fmt.Errorf("seed record for %s: status=%d err=%v", tid, st, err)
			}
			var created struct {
				ID string `json:"id"`
			}
			if json.Unmarshal(body, &created) == nil {
				seedIDs[tid] = created.ID
			}
			_, _, _ = DoJSON(ctx, client, http.MethodPost, baseURL+"/api/collections/"+SoakVectorsCollection+"/records", primary.Token, map[string]any{
				"tenant_id": tid,
				"label":     "seed_" + slug,
				"embedding": MakeVector(t+1, vecDims),
			})
		}
	}

	return &Fixtures{
		SuperuserEmail: superEmail,
		SuperuserPass:  superPass,
		SuperuserToken: token,
		TenantIDs:      tenantIDs,
		Users:          users,
		SeedIDsByTen:   seedIDs,
		VectorDims:     vecDims,
	}, nil
}

// RefreshTokens refreshes superuser and synthetic user JWTs so tokens never expire during a 168h run.
func (f *Fixtures) RefreshTokens(ctx context.Context, client *http.Client, baseURL string) error {
	baseURL = strings.TrimRight(baseURL, "/")
	tok, err := AuthSuperuser(ctx, client, baseURL, f.SuperuserEmail, f.SuperuserPass)
	if err != nil {
		return err
	}
	f.mu.Lock()
	f.SuperuserToken = tok
	f.mu.Unlock()

	f.mu.RLock()
	n := len(f.Users)
	f.mu.RUnlock()
	for i := range n {
		f.mu.RLock()
		u := f.Users[i]
		f.mu.RUnlock()
		st, raw, err := DoJSON(ctx, client, http.MethodPost, baseURL+"/api/collections/users/auth-refresh", u.Token, nil)
		if err != nil || st != http.StatusOK {
			st, raw, err = DoJSON(ctx, client, http.MethodPost, baseURL+"/api/collections/users/auth-with-password", "", map[string]string{
				"identity": u.Email,
				"password": u.Password,
			})
		}
		if err == nil && st == http.StatusOK {
			var resp struct {
				Token string `json:"token"`
			}
			if json.Unmarshal(raw, &resp) == nil && resp.Token != "" {
				f.mu.Lock()
				f.Users[i].Token = resp.Token
				f.mu.Unlock()
			}
		}
	}
	return nil
}

// SuperToken returns the current superuser JWT safely.
func (f *Fixtures) SuperToken() string {
	f.mu.RLock()
	defer f.mu.RUnlock()
	return f.SuperuserToken
}

// UserForTenant returns an authenticated synthetic user belonging to tenantID.
func (f *Fixtures) UserForTenant(tenantID string) (SyntheticUser, bool) {
	f.mu.RLock()
	defer f.mu.RUnlock()
	for _, u := range f.Users {
		if u.TenantID == tenantID {
			return u, true
		}
	}
	return SyntheticUser{}, false
}

// ForeignUserForTenant returns an authenticated synthetic user belonging to a different tenant.
func (f *Fixtures) ForeignUserForTenant(tenantID string) (SyntheticUser, bool) {
	f.mu.RLock()
	defer f.mu.RUnlock()
	for _, u := range f.Users {
		if u.TenantID != tenantID {
			return u, true
		}
	}
	return SyntheticUser{}, false
}

// FetchTenantRLSToken obtains a short-lived cryptographic RLS JWT for direct PostgreSQL
// ruxbase_rls.set_claims verification via POST /api/rls/token.
func FetchTenantRLSToken(ctx context.Context, client *http.Client, baseURL, userJWT string, durationSec int64) (string, error) {
	if durationSec < 60 {
		durationSec = 60
	}
	st, raw, err := DoJSON(ctx, client, http.MethodPost, strings.TrimRight(baseURL, "/")+"/api/rls/token", userJWT, map[string]any{
		"duration": durationSec,
	})
	if err != nil || st != http.StatusOK {
		return "", fmt.Errorf("fetch /api/rls/token: status=%d err=%v", st, err)
	}
	var resp struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil || resp.Token == "" {
		return "", errors.New("empty RLS token response")
	}
	return resp.Token, nil
}

// Runner executes mixed synthetic customer journeys against Ruxbase.
type Runner struct {
	client   *http.Client
	baseURL  string
	fixtures *Fixtures
	store    *state.Store
	seq      atomic.Int64

	// recentIDs is an exclusive checkout pool: an ID checked out for update or delete
	// is removed from the pool until update completes, preventing concurrent write races.
	recentMu  sync.Mutex
	recentIDs map[string][]string
}

// NewRunner constructs a customer-journey runner backed by the durable campaign store.
func NewRunner(client *http.Client, baseURL string, fixtures *Fixtures, store *state.Store) *Runner {
	return &Runner{
		client:    client,
		baseURL:   strings.TrimRight(baseURL, "/"),
		fixtures:  fixtures,
		store:     store,
		recentIDs: make(map[string][]string),
	}
}

// ExecuteMixed dispatches a realistic customer journey operation according to writeRatio.
func (r *Runner) ExecuteMixed(ctx context.Context, rng *rand.Rand, writeRatio float64) OpOutcome {
	r.fixtures.mu.RLock()
	if len(r.fixtures.Users) == 0 {
		r.fixtures.mu.RUnlock()
		return OpOutcome{Kind: OpCRUDRead, GenFailure: true, Err: errors.New("no synthetic users loaded")}
	}
	uIdx := rng.IntN(len(r.fixtures.Users))
	user := r.fixtures.Users[uIdx]
	otherIdx := (uIdx + UsersPerTenant) % len(r.fixtures.Users)
	other := r.fixtures.Users[otherIdx]
	foreignSeedID := r.fixtures.SeedIDsByTen[other.TenantID]
	r.fixtures.mu.RUnlock()

	roll := rng.Float64()
	switch {
	case roll < 0.05:
		return r.runCrossTenantNegative(ctx, user, other.TenantID, foreignSeedID)
	case roll < 0.09:
		return r.runAuthJourney(ctx, user)
	case roll < 0.12:
		return r.runFileStorageJourney(ctx, user)
	case roll < 0.16:
		return r.runVectorSearch(ctx, user, rng)
	case roll < 0.19:
		return r.runRealtimeSync(ctx, user)
	case roll < 0.19+writeRatio:
		wRoll := rng.Float64()
		switch {
		case wRoll < 0.65:
			return r.runCRUDCreate(ctx, user, rng)
		case wRoll < 0.90:
			return r.runCRUDUpdate(ctx, user, rng)
		default:
			return r.runCRUDDelete(ctx, user, rng)
		}
	default:
		return r.runCRUDListRead(ctx, user, rng)
	}
}

func (r *Runner) runAuthJourney(ctx context.Context, u SyntheticUser) OpOutcome {
	t0 := time.Now()
	st, raw, err := DoJSON(ctx, r.client, http.MethodPost, r.baseURL+"/api/collections/users/auth-refresh", u.Token, nil)
	if err != nil {
		return classifyNetErr(OpAuthLifecycle, time.Since(t0), 1, 0, err)
	}
	if st != http.StatusOK {
		return OpOutcome{Kind: OpAuthLifecycle, StatusCode: st, Latency: time.Since(t0), HTTPAttempted: 1, AppFailure: true, Err: fmt.Errorf("auth-refresh status %d", st)}
	}
	var resp struct {
		Token string `json:"token"`
	}
	if json.Unmarshal(raw, &resp) != nil || resp.Token == "" {
		return OpOutcome{Kind: OpAuthLifecycle, StatusCode: st, Latency: time.Since(t0), HTTPAttempted: 1, IntegrityErr: true, AppFailure: true, Err: errors.New("empty refreshed token")}
	}
	st2, _, err := DoJSON(ctx, r.client, http.MethodGet, r.baseURL+"/api/collections/users/records/"+u.UserID, resp.Token, nil)
	if err != nil {
		return classifyNetErr(OpAuthLifecycle, time.Since(t0), 2, 1, err)
	}
	if st2 != http.StatusOK {
		return OpOutcome{Kind: OpAuthLifecycle, StatusCode: st2, Latency: time.Since(t0), HTTPAttempted: 2, HTTPSucceeded: 1, AppFailure: true, Err: fmt.Errorf("profile read status %d", st2)}
	}
	return OpOutcome{Kind: OpAuthLifecycle, StatusCode: st2, Latency: time.Since(t0), HTTPAttempted: 2, HTTPSucceeded: 2}
}

func (r *Runner) recordIntent(entry state.LedgerEntry) error {
	if r.store == nil {
		return nil
	}
	entry.Phase = "intent"
	entry.TimestampUTC = time.Now().UTC().Format(time.RFC3339Nano)
	_, err := r.store.AppendLedger(entry)
	return err
}

func (r *Runner) recordAck(entry state.LedgerEntry, committed bool, httpStatus int, err error) error {
	if r.store == nil {
		return nil
	}
	entry.Phase = "ack"
	entry.TimestampUTC = time.Now().UTC().Format(time.RFC3339Nano)
	entry.HTTPStatus = httpStatus
	entry.Committed = &committed
	if err != nil {
		entry.Error = err.Error()
	}
	_, persistErr := r.store.AppendLedger(entry)
	return persistErr
}

func (r *Runner) runCRUDCreate(ctx context.Context, u SyntheticUser, rng *rand.Rand) OpOutcome {
	t0 := time.Now()
	seq := r.seq.Add(1)
	opID := fmt.Sprintf("op-%d-%d", time.Now().UTC().UnixNano(), seq)
	title := fmt.Sprintf("Soak Record %s #%d", u.TenantID, seq)
	chk := CanonicalRecordChecksum(opID, title)
	cat := fmt.Sprintf("cat_%d", rng.IntN(8))

	intent := state.LedgerEntry{
		OpID:         opID,
		Kind:         "record_create",
		TenantID:     u.TenantID,
		Collection:   SoakItemsCollection,
		ExpectedHash: chk,
		ExpectedText: title,
	}
	if err := r.recordIntent(intent); err != nil {
		return OpOutcome{Kind: OpCRUDWrite, Latency: time.Since(t0), LedgerPersistErr: true, IntegrityErr: true, GenFailure: true, Err: err}
	}

	st, raw, err := DoJSON(ctx, r.client, http.MethodPost, r.baseURL+"/api/collections/"+SoakItemsCollection+"/records", u.Token, map[string]any{
		"tenant_id": u.TenantID,
		"owner":     u.UserID,
		"op_id":     opID,
		"category":  cat,
		"seq":       seq,
		"amount":    math.Round((rng.Float64()*999.0+1.0)*100) / 100,
		"title":     title,
		"body":      fmt.Sprintf("Synthetic payload for %s op=%s", u.TenantID, opID),
		"checksum":  chk,
	})
	if err != nil {
		if ackErr := r.recordAck(intent, false, 0, err); ackErr != nil {
			return OpOutcome{Kind: OpCRUDWrite, Latency: time.Since(t0), HTTPAttempted: 1, MutationsAttempted: 1, LedgerPersistErr: true, IntegrityErr: true, GenFailure: true, Err: ackErr}
		}
		out := classifyNetErr(OpCRUDWrite, time.Since(t0), 1, 0, err)
		out.MutationsAttempted = 1
		return out
	}
	if st != http.StatusOK {
		errMsg := fmt.Errorf("create status %d", st)
		if ackErr := r.recordAck(intent, false, st, errMsg); ackErr != nil {
			return OpOutcome{Kind: OpCRUDWrite, StatusCode: st, Latency: time.Since(t0), HTTPAttempted: 1, MutationsAttempted: 1, LedgerPersistErr: true, IntegrityErr: true, GenFailure: true, Err: ackErr}
		}
		return OpOutcome{Kind: OpCRUDWrite, StatusCode: st, Latency: time.Since(t0), HTTPAttempted: 1, MutationsAttempted: 1, AppFailure: true, Err: errMsg}
	}

	var rec struct {
		ID       string `json:"id"`
		TenantID string `json:"tenant_id"`
	}
	if json.Unmarshal(raw, &rec) != nil || rec.ID == "" {
		decErr := errors.New("missing created id")
		ackErr := r.recordAck(intent, false, st, decErr)
		return OpOutcome{Kind: OpCRUDWrite, StatusCode: st, Latency: time.Since(t0), HTTPAttempted: 1, MutationsAttempted: 1, LedgerPersistErr: ackErr != nil, IntegrityErr: true, AppFailure: ackErr == nil, GenFailure: ackErr != nil, Err: errors.Join(decErr, ackErr)}
	}
	if rec.TenantID != u.TenantID {
		leakErr := fmt.Errorf("tenant mismatch on create: got %s want %s", rec.TenantID, u.TenantID)
		ackErr := r.recordAck(intent, false, st, leakErr)
		return OpOutcome{
			Kind: OpCRUDWrite, StatusCode: st, Latency: time.Since(t0),
			HTTPAttempted: 1, MutationsAttempted: 1, LedgerPersistErr: ackErr != nil,
			CrossTenantLk: true,
			Leak: &state.LeakEvidence{
				TimestampUTC:   time.Now().UTC().Format(time.RFC3339Nano),
				Channel:        "http",
				Operation:      string(OpCRUDWrite),
				Collection:     SoakItemsCollection,
				StatusCode:     st,
				ExpectedTenant: u.TenantID,
				ActualTenant:   rec.TenantID,
				RecordID:       rec.ID,
			},
			IntegrityErr: true, AppFailure: true, GenFailure: ackErr != nil, Err: errors.Join(leakErr, ackErr),
		}
	}

	intent.EntityID = rec.ID
	if ackErr := r.recordAck(intent, true, st, nil); ackErr != nil {
		return OpOutcome{Kind: OpCRUDWrite, StatusCode: st, Latency: time.Since(t0), HTTPAttempted: 1, HTTPSucceeded: 1, MutationsAttempted: 1, MutationsCommitted: 1, LedgerPersistErr: true, IntegrityErr: true, GenFailure: true, Err: ackErr}
	}

	r.returnID(u.TenantID, rec.ID)
	return OpOutcome{Kind: OpCRUDWrite, StatusCode: st, Latency: time.Since(t0), HTTPAttempted: 1, HTTPSucceeded: 1, MutationsAttempted: 1, MutationsCommitted: 1}
}

func (r *Runner) runCRUDUpdate(ctx context.Context, u SyntheticUser, rng *rand.Rand) OpOutcome {
	id := r.checkoutID(u.TenantID)
	if id == "" {
		// Never silently fake a no-op; perform a real create instead.
		return r.runCRUDCreate(ctx, u, rng)
	}
	t0 := time.Now()
	seq := r.seq.Add(1)
	opID := fmt.Sprintf("upd-%d-%d", time.Now().UTC().UnixNano(), seq)
	title := fmt.Sprintf("Updated Soak %s #%d", u.TenantID, seq)
	chk := CanonicalRecordChecksum(opID, title)

	intent := state.LedgerEntry{
		OpID:         opID,
		Kind:         "record_update",
		TenantID:     u.TenantID,
		Collection:   SoakItemsCollection,
		EntityID:     id,
		ExpectedHash: chk,
		ExpectedText: title,
	}
	if err := r.recordIntent(intent); err != nil {
		r.returnID(u.TenantID, id)
		return OpOutcome{Kind: OpCRUDUpdate, Latency: time.Since(t0), LedgerPersistErr: true, IntegrityErr: true, GenFailure: true, Err: err}
	}

	st, _, err := DoJSON(ctx, r.client, http.MethodPatch, r.baseURL+"/api/collections/"+SoakItemsCollection+"/records/"+id, u.Token, map[string]any{
		"op_id":    opID,
		"title":    title,
		"checksum": chk,
	})
	if err != nil {
		// Record non-committed ack on transport/error paths; do not return id blindly while server state is uncertain.
		ackErr := r.recordAck(intent, false, st, err)
		out := classifyNetErr(OpCRUDUpdate, time.Since(t0), 1, 0, err)
		out.MutationsAttempted = 1
		if ackErr != nil {
			out.LedgerPersistErr = true
			out.IntegrityErr = true
			out.GenFailure = true
			out.Err = errors.Join(err, ackErr)
		}
		return out
	}
	if st != http.StatusOK {
		errMsg := fmt.Errorf("update status %d", st)
		ackErr := r.recordAck(intent, false, st, errMsg)
		if st != http.StatusNotFound {
			r.returnID(u.TenantID, id)
		}
		if ackErr != nil {
			return OpOutcome{Kind: OpCRUDUpdate, StatusCode: st, Latency: time.Since(t0), HTTPAttempted: 1, MutationsAttempted: 1, LedgerPersistErr: true, IntegrityErr: true, GenFailure: true, Err: errors.Join(errMsg, ackErr)}
		}
		return OpOutcome{Kind: OpCRUDUpdate, StatusCode: st, Latency: time.Since(t0), HTTPAttempted: 1, MutationsAttempted: 1, AppFailure: true, Err: errMsg}
	}

	if ackErr := r.recordAck(intent, true, st, nil); ackErr != nil {
		r.returnID(u.TenantID, id)
		return OpOutcome{Kind: OpCRUDUpdate, StatusCode: st, Latency: time.Since(t0), HTTPAttempted: 1, HTTPSucceeded: 1, MutationsAttempted: 1, MutationsCommitted: 1, LedgerPersistErr: true, IntegrityErr: true, GenFailure: true, Err: ackErr}
	}
	r.returnID(u.TenantID, id)
	return OpOutcome{Kind: OpCRUDUpdate, StatusCode: st, Latency: time.Since(t0), HTTPAttempted: 1, HTTPSucceeded: 1, MutationsAttempted: 1, MutationsCommitted: 1}
}

func (r *Runner) runCRUDDelete(ctx context.Context, u SyntheticUser, rng *rand.Rand) OpOutcome {
	id := r.checkoutID(u.TenantID)
	if id == "" {
		// Never fabricate a fake 204 NoContent no-op; run a real list read instead.
		out := r.runCRUDListRead(ctx, u, rng)
		out.NoOpSkipped = 1
		return out
	}
	t0 := time.Now()
	seq := r.seq.Add(1)
	opID := fmt.Sprintf("del-%d-%d", time.Now().UTC().UnixNano(), seq)

	intent := state.LedgerEntry{
		OpID:       opID,
		Kind:       "record_delete",
		TenantID:   u.TenantID,
		Collection: SoakItemsCollection,
		EntityID:   id,
		Deleted:    true,
	}
	if err := r.recordIntent(intent); err != nil {
		r.returnID(u.TenantID, id)
		return OpOutcome{Kind: OpCRUDDelete, Latency: time.Since(t0), LedgerPersistErr: true, IntegrityErr: true, GenFailure: true, Err: err}
	}

	st, _, err := DoJSON(ctx, r.client, http.MethodDelete, r.baseURL+"/api/collections/"+SoakItemsCollection+"/records/"+id, u.Token, nil)
	if err != nil {
		ackErr := r.recordAck(intent, false, 0, err)
		out := classifyNetErr(OpCRUDDelete, time.Since(t0), 1, 0, err)
		out.MutationsAttempted = 1
		if ackErr != nil {
			out.LedgerPersistErr = true
			out.IntegrityErr = true
			out.GenFailure = true
			out.Err = errors.Join(err, ackErr)
		}
		return out
	}
	if st != http.StatusNoContent {
		errMsg := fmt.Errorf("delete status %d", st)
		if ackErr := r.recordAck(intent, false, st, errMsg); ackErr != nil {
			return OpOutcome{Kind: OpCRUDDelete, StatusCode: st, Latency: time.Since(t0), HTTPAttempted: 1, MutationsAttempted: 1, LedgerPersistErr: true, IntegrityErr: true, GenFailure: true, Err: errors.Join(errMsg, ackErr)}
		}
		return OpOutcome{Kind: OpCRUDDelete, StatusCode: st, Latency: time.Since(t0), HTTPAttempted: 1, MutationsAttempted: 1, AppFailure: true, Err: errMsg}
	}

	if ackErr := r.recordAck(intent, true, st, nil); ackErr != nil {
		return OpOutcome{Kind: OpCRUDDelete, StatusCode: st, Latency: time.Since(t0), HTTPAttempted: 1, HTTPSucceeded: 1, MutationsAttempted: 1, MutationsCommitted: 1, LedgerPersistErr: true, IntegrityErr: true, GenFailure: true, Err: ackErr}
	}
	return OpOutcome{Kind: OpCRUDDelete, StatusCode: st, Latency: time.Since(t0), HTTPAttempted: 1, HTTPSucceeded: 1, MutationsAttempted: 1, MutationsCommitted: 1}
}

func (r *Runner) runCRUDListRead(ctx context.Context, u SyntheticUser, rng *rand.Rand) OpOutcome {
	t0 := time.Now()
	cat := fmt.Sprintf("cat_%d", rng.IntN(8))
	q := url.Values{}
	q.Set("page", "1")
	q.Set("perPage", "20")
	q.Set("sort", "-seq")
	q.Set("filter", fmt.Sprintf("category='%s'", cat))

	st, raw, err := DoJSON(ctx, r.client, http.MethodGet, r.baseURL+"/api/collections/"+SoakItemsCollection+"/records?"+q.Encode(), u.Token, nil)
	if err != nil {
		return classifyNetErr(OpCRUDRead, time.Since(t0), 1, 0, err)
	}
	if st != http.StatusOK {
		return OpOutcome{Kind: OpCRUDRead, StatusCode: st, Latency: time.Since(t0), HTTPAttempted: 1, AppFailure: true, Err: fmt.Errorf("list status %d", st)}
	}
	var lr struct {
		Items []struct {
			TenantID string `json:"tenant_id"`
		} `json:"items"`
	}
	if json.Unmarshal(raw, &lr) != nil {
		return OpOutcome{Kind: OpCRUDRead, StatusCode: st, Latency: time.Since(t0), HTTPAttempted: 1, IntegrityErr: true, AppFailure: true, Err: errors.New("invalid list JSON")}
	}
	for _, it := range lr.Items {
		if it.TenantID != u.TenantID {
			return OpOutcome{
				Kind: OpCRUDRead, StatusCode: st, Latency: time.Since(t0),
				HTTPAttempted: 1, HTTPSucceeded: 1, CrossTenantChk: true, CrossTenantLk: true,
				Leak: &state.LeakEvidence{
					TimestampUTC:   time.Now().UTC().Format(time.RFC3339Nano),
					Channel:        "http",
					Operation:      string(OpCRUDRead),
					Collection:     SoakItemsCollection,
					StatusCode:     st,
					ExpectedTenant: u.TenantID,
					ActualTenant:   it.TenantID,
				},
				IntegrityErr: true, AppFailure: true, Err: fmt.Errorf("RLS LEAK in list: caller=%s got=%s", u.TenantID, it.TenantID),
			}
		}
	}
	return OpOutcome{Kind: OpCRUDRead, StatusCode: st, Latency: time.Since(t0), HTTPAttempted: 1, HTTPSucceeded: 1, CrossTenantChk: true}
}

func (r *Runner) runCrossTenantNegative(ctx context.Context, caller SyntheticUser, foreignTenant, foreignID string) OpOutcome {
	t0 := time.Now()
	httpAtt := 0
	httpOK := 0
	expectedDenials := 0
	if foreignID != "" {
		httpAtt++
		st, _, err := DoJSON(ctx, r.client, http.MethodGet, r.baseURL+"/api/collections/"+SoakItemsCollection+"/records/"+foreignID, caller.Token, nil)
		if err != nil {
			return classifyNetErr(OpCrossTenantDeny, time.Since(t0), httpAtt, httpOK, err)
		}
		if st >= 200 && st < 300 {
			return OpOutcome{
				Kind: OpCrossTenantDeny, StatusCode: st, Latency: time.Since(t0),
				HTTPAttempted: httpAtt, HTTPSucceeded: httpAtt, CrossTenantChk: true, CrossTenantLk: true,
				Leak: &state.LeakEvidence{
					TimestampUTC:   time.Now().UTC().Format(time.RFC3339Nano),
					Channel:        "http",
					Operation:      string(OpCrossTenantDeny),
					Collection:     SoakItemsCollection,
					StatusCode:     st,
					ExpectedTenant: caller.TenantID,
					ActualTenant:   foreignTenant,
					RecordID:       foreignID,
				},
				IntegrityErr: true, AppFailure: true, Err: fmt.Errorf("CROSS-TENANT GET LEAK: %s read %s/%s status=%d", caller.TenantID, foreignTenant, foreignID, st),
			}
		}
		if st != http.StatusNotFound && st != http.StatusForbidden {
			return OpOutcome{Kind: OpCrossTenantDeny, StatusCode: st, Latency: time.Since(t0), HTTPAttempted: httpAtt, AppFailure: true, Err: fmt.Errorf("cross-tenant get unexpected status=%d", st)}
		}
		httpOK++
		expectedDenials++
	}
	httpAtt++
	st, _, err := DoJSON(ctx, r.client, http.MethodPost, r.baseURL+"/api/collections/"+SoakItemsCollection+"/records", caller.Token, map[string]any{
		"tenant_id": foreignTenant,
		"title":     "FORGED_CROSS_TENANT_SOAK",
	})
	if err != nil {
		return classifyNetErr(OpCrossTenantDeny, time.Since(t0), httpAtt, httpOK, err)
	}
	if st == http.StatusOK || st == http.StatusCreated {
		return OpOutcome{
			Kind: OpCrossTenantDeny, StatusCode: st, Latency: time.Since(t0),
			HTTPAttempted: httpAtt, HTTPSucceeded: httpAtt, CrossTenantChk: true, CrossTenantLk: true,
			Leak: &state.LeakEvidence{
				TimestampUTC:   time.Now().UTC().Format(time.RFC3339Nano),
				Channel:        "http",
				Operation:      string(OpCrossTenantDeny) + "_write",
				Collection:     SoakItemsCollection,
				StatusCode:     st,
				ExpectedTenant: caller.TenantID,
				ActualTenant:   foreignTenant,
			},
			IntegrityErr: true, AppFailure: true, Err: fmt.Errorf("CROSS-TENANT WRITE LEAK: %s wrote into %s status=%d", caller.TenantID, foreignTenant, st),
		}
	}
	if st != http.StatusBadRequest && st != http.StatusForbidden && st != http.StatusNotFound {
		return OpOutcome{Kind: OpCrossTenantDeny, StatusCode: st, Latency: time.Since(t0), HTTPAttempted: httpAtt, HTTPSucceeded: httpOK, AppFailure: true, Err: fmt.Errorf("cross-tenant write unexpected status=%d", st)}
	}
	httpOK++
	expectedDenials++
	return OpOutcome{
		Kind:                OpCrossTenantDeny,
		StatusCode:          st,
		Latency:             time.Since(t0),
		HTTPAttempted:       httpAtt,
		HTTPSucceeded:       httpOK,
		CrossTenantChk:      true,
		ExpectedAuthDenial:  true,
		ExpectedAuthDenials: expectedDenials,
	}
}

func (r *Runner) runFileStorageJourney(ctx context.Context, u SyntheticUser) OpOutcome {
	t0 := time.Now()
	seq := r.seq.Add(1)
	payload := bytes.Repeat([]byte(fmt.Sprintf("ruxbase-soak-blob-%s-%08d-", u.TenantID, seq)), 1024)
	wantHash := sha256HexBytes(payload)

	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	_ = mw.WriteField("tenant_id", u.TenantID)
	_ = mw.WriteField("owner", u.UserID)
	_ = mw.WriteField("category", "cat_file")
	_ = mw.WriteField("seq", fmt.Sprintf("%d", seq))
	_ = mw.WriteField("title", fmt.Sprintf("File %d", seq))
	_ = mw.WriteField("checksum", wantHash)
	part, err := mw.CreateFormFile("attachment", fmt.Sprintf("soak_%d.bin", seq))
	if err != nil {
		return OpOutcome{Kind: OpFileUpload, GenFailure: true, Latency: time.Since(t0), Err: err}
	}
	_, _ = part.Write(payload)
	_ = mw.Close()

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, r.baseURL+"/api/collections/"+SoakItemsCollection+"/records", &buf)
	if err != nil {
		return OpOutcome{Kind: OpFileUpload, GenFailure: true, Latency: time.Since(t0), Err: err}
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set("Authorization", u.Token)
	resp, err := r.client.Do(req)
	if err != nil {
		out := classifyNetErr(OpFileUpload, time.Since(t0), 1, 0, err)
		out.MutationsAttempted = 1
		return out
	}
	raw, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return OpOutcome{Kind: OpFileUpload, StatusCode: resp.StatusCode, Latency: time.Since(t0), HTTPAttempted: 1, MutationsAttempted: 1, AppFailure: true, Err: fmt.Errorf("file upload status %d", resp.StatusCode)}
	}
	var created struct {
		ID         string `json:"id"`
		Attachment string `json:"attachment"`
	}
	if json.Unmarshal(raw, &created) != nil || created.ID == "" || created.Attachment == "" {
		return OpOutcome{Kind: OpFileUpload, StatusCode: resp.StatusCode, Latency: time.Since(t0), HTTPAttempted: 1, MutationsAttempted: 1, IntegrityErr: true, AppFailure: true, Err: errors.New("missing attachment filename")}
	}

	dlReq, _ := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("%s/api/files/%s/%s/%s", r.baseURL, SoakItemsCollection, created.ID, created.Attachment), nil)
	dlReq.Header.Set("Authorization", u.Token)
	dlResp, err := r.client.Do(dlReq)
	if err != nil {
		out := classifyNetErr(OpFileUpload, time.Since(t0), 2, 1, err)
		out.MutationsAttempted = 1
		out.MutationsCommitted = 1
		return out
	}
	h := sha256.New()
	_, copyErr := io.Copy(h, dlResp.Body)
	_ = dlResp.Body.Close()
	if copyErr != nil {
		out := classifyNetErr(OpFileUpload, time.Since(t0), 2, 1, copyErr)
		out.StatusCode = dlResp.StatusCode
		out.MutationsAttempted = 1
		out.MutationsCommitted = 1
		return out
	}
	if dlResp.StatusCode != http.StatusOK {
		return OpOutcome{Kind: OpFileUpload, StatusCode: dlResp.StatusCode, Latency: time.Since(t0), HTTPAttempted: 2, HTTPSucceeded: 1, MutationsAttempted: 1, MutationsCommitted: 1, AppFailure: true, Err: fmt.Errorf("file download status=%d", dlResp.StatusCode)}
	}
	gotHash := hex.EncodeToString(h.Sum(nil))
	if gotHash != wantHash {
		return OpOutcome{Kind: OpFileUpload, StatusCode: dlResp.StatusCode, Latency: time.Since(t0), HTTPAttempted: 2, HTTPSucceeded: 2, MutationsAttempted: 1, MutationsCommitted: 1, IntegrityErr: true, AppFailure: true, Err: fmt.Errorf("STORAGE SHA-256 MISMATCH: want=%s got=%s", wantHash, gotHash)}
	}

	delStatus, _, delErr := DoJSON(ctx, r.client, http.MethodDelete, r.baseURL+"/api/collections/"+SoakItemsCollection+"/records/"+created.ID, u.Token, nil)
	if delErr != nil {
		out := classifyNetErr(OpFileUpload, time.Since(t0), 3, 2, delErr)
		out.MutationsAttempted = 2
		out.MutationsCommitted = 1
		return out
	}
	if delStatus != http.StatusNoContent {
		return OpOutcome{Kind: OpFileUpload, StatusCode: delStatus, Latency: time.Since(t0), HTTPAttempted: 3, HTTPSucceeded: 2, MutationsAttempted: 2, MutationsCommitted: 1, AppFailure: true, Err: fmt.Errorf("file cleanup delete status=%d", delStatus)}
	}
	return OpOutcome{Kind: OpFileUpload, StatusCode: dlResp.StatusCode, Latency: time.Since(t0), HTTPAttempted: 3, HTTPSucceeded: 3, MutationsAttempted: 2, MutationsCommitted: 2}
}

func (r *Runner) runVectorSearch(ctx context.Context, u SyntheticUser, rng *rand.Rand) OpOutcome {
	t0 := time.Now()
	st, raw, err := DoJSON(ctx, r.client, http.MethodPost, r.baseURL+"/api/collections/"+SoakVectorsCollection+"/vector-search", u.Token, map[string]any{
		"field":  "embedding",
		"vector": MakeVector(rng.IntN(64)+1, r.fixtures.VectorDims),
		"k":      5,
	})
	if err != nil {
		return classifyNetErr(OpVectorSearch, time.Since(t0), 1, 0, err)
	}
	if st != http.StatusOK {
		return OpOutcome{Kind: OpVectorSearch, StatusCode: st, Latency: time.Since(t0), HTTPAttempted: 1, AppFailure: true, Err: fmt.Errorf("vector-search status %d", st)}
	}
	var vr struct {
		Items []struct {
			TenantID string `json:"tenant_id"`
		} `json:"items"`
	}
	if json.Unmarshal(raw, &vr) == nil {
		for _, it := range vr.Items {
			if it.TenantID != u.TenantID {
				return OpOutcome{
					Kind: OpVectorSearch, StatusCode: st, Latency: time.Since(t0),
					HTTPAttempted: 1, HTTPSucceeded: 1, CrossTenantChk: true, CrossTenantLk: true,
					Leak: &state.LeakEvidence{
						TimestampUTC:   time.Now().UTC().Format(time.RFC3339Nano),
						Channel:        "http",
						Operation:      string(OpVectorSearch),
						Collection:     SoakVectorsCollection,
						StatusCode:     st,
						ExpectedTenant: u.TenantID,
						ActualTenant:   it.TenantID,
					},
					IntegrityErr: true, AppFailure: true, Err: fmt.Errorf("VECTOR CROSS-TENANT LEAK: caller=%s got=%s", u.TenantID, it.TenantID),
				}
			}
		}
	}
	return OpOutcome{Kind: OpVectorSearch, StatusCode: st, Latency: time.Since(t0), HTTPAttempted: 1, HTTPSucceeded: 1, CrossTenantChk: true}
}

func (r *Runner) runRealtimeSync(ctx context.Context, u SyntheticUser) OpOutcome {
	t0 := time.Now()
	since := time.Now().UTC().Add(-2 * time.Minute).Format(time.RFC3339)
	target := fmt.Sprintf("%s/api/realtime/sync?collection=%s&since=%s", r.baseURL, url.QueryEscape(SoakItemsCollection), url.QueryEscape(since))
	st, _, err := DoJSON(ctx, r.client, http.MethodGet, target, u.Token, nil)
	if err != nil {
		return classifyNetErr(OpRealtimeSync, time.Since(t0), 1, 0, err)
	}
	if st != http.StatusOK {
		return OpOutcome{Kind: OpRealtimeSync, StatusCode: st, Latency: time.Since(t0), HTTPAttempted: 1, AppFailure: true, Err: fmt.Errorf("realtime sync status %d", st)}
	}
	return OpOutcome{Kind: OpRealtimeSync, StatusCode: st, Latency: time.Since(t0), HTTPAttempted: 1, HTTPSucceeded: 1}
}

// RunExplainProbe executes periodic EXPLAIN (ANALYZE, BUFFERS) on safe representative queries.
func RunExplainProbe(ctx context.Context, pool *pgxpool.Pool, tenantID string) ([]string, error) {
	if pool == nil {
		return nil, nil
	}
	rows, err := pool.Query(ctx, `
		EXPLAIN (ANALYZE, BUFFERS)
		SELECT id, tenant_id, category, seq, title
		FROM soak_items
		WHERE tenant_id = $1
		ORDER BY seq DESC
		LIMIT 20
	`, tenantID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var plan []string
	for rows.Next() {
		var line string
		if rows.Scan(&line) == nil {
			plan = append(plan, line)
		}
	}
	return plan, rows.Err()
}

// SSESnapshot holds secret-free cumulative SSE observability counters and per-subscriber/tenant coverage breakdowns.
type SSESnapshot struct {
	ConnAttempts                 int64            `json:"connAttempts"`
	ConnSuccess                  int64            `json:"connSuccess"`
	SubSuccess                   int64            `json:"subSuccess"`
	DistinctSubscribersBound     int              `json:"distinctSubscribersBound"`
	DistinctSubscribersDeliv     int              `json:"distinctSubscribersDelivered"`
	DistinctTenantsDeliv         int              `json:"distinctTenantsDelivered"`
	ActiveClients                int64            `json:"activeSubscribedClients"`
	SubFailures                  int64            `json:"subFailures"`
	SubFailuresByClass           map[string]int64 `json:"subFailuresByClass,omitempty"`
	DisconnectCauses             map[string]int64 `json:"disconnectCauses,omitempty"`
	Reconnects                   int64            `json:"reconnectAttempts"`
	PlannedReconnects            int64            `json:"plannedReconnects"`
	PlannedReconnectOverlap      int64            `json:"plannedReconnectOverlap"`
	UnexpectedReconnects         int64            `json:"unexpectedReconnects"`
	EventsRecv                   int64            `json:"eventsRecv"`
	ReplayEventsRecv             int64            `json:"replayEventsRecv"`
	ResyncRequests               int64            `json:"resyncRequests"`
	ResyncCompleted              int64            `json:"resyncCompleted"`
	RecoveryEvidenceMode         string           `json:"recoveryEvidenceMode"`
	UnknownOriginEvents          int64            `json:"unknownOriginEvents"`
	EventsDuringRecovery         int64            `json:"eventsDuringRecovery"`
	OutstandingResync            int64            `json:"outstandingResync"`
	DuplicateEvents              int64            `json:"duplicateEvents"`
	MalformedEvents              int64            `json:"malformedEvents"`
	ConsecutiveAuthErrors        int64            `json:"consecutiveAuthErrors"`
	RecoveryEvidenceEnabled      bool             `json:"recoveryEvidenceEnabled,omitempty"`
	RecoveryEvidenceFailed       bool             `json:"recoveryEvidenceFailed,omitempty"`
	RecoveryEvidenceFinalized    bool             `json:"recoveryEvidenceFinalized,omitempty"`
	RecoveryEvidenceFailureClass string           `json:"recoveryEvidenceFailureClass,omitempty"`
}

// SSEPool maintains persistent multi-tenant SSE subscriptions with periodic planned reconnects,
// cursor reconnect attempts, secret-free observability, and cross-tenant event isolation checks (Journey D).
type SSEPool struct {
	baseURL  string
	fixtures *Fixtures
	client   *http.Client
	count    int

	// PlannedReconnectBaseTTL controls per-subscriber planned reconnect rotation (default 5m + stagger).
	PlannedReconnectBaseTTL time.Duration
	// BackoffBase controls initial exponential retry backoff (default 1s; capped at 15s).
	BackoffBase time.Duration
	BackoffMax  time.Duration

	ConnAttempts            atomic.Int64
	ConnSuccess             atomic.Int64
	SubSuccess              atomic.Int64
	ActiveClients           atomic.Int64 // ONLY authenticated, subscribed clients (after POST 204)
	SubFailures             atomic.Int64
	Reconnects              atomic.Int64
	PlannedReconnects       atomic.Int64
	PlannedReconnectOverlap atomic.Int64
	UnexpectedReconnects    atomic.Int64
	EventsRecv              atomic.Int64 // ONLY valid application record events (excludes control messages)
	ReplayEventsRecv        atomic.Int64
	ResyncRequests          atomic.Int64
	ResyncCompleted         atomic.Int64
	EventsDuringRecovery    atomic.Int64
	DuplicateEvents         atomic.Int64
	MalformedEvents         atomic.Int64
	ConsecutiveAuthErrors   atomic.Int64
	Leaks                   atomic.Int64

	diagMu               sync.Mutex
	subFailuresByClass   map[string]int64
	disconnectCauses     map[string]int64
	boundSubscribers     map[int]bool
	deliveredSubscribers map[int]bool
	deliveredTenants     map[string]bool

	leakMu     sync.Mutex
	leakEvents []state.LeakEvidence

	evidenceEnabled              atomic.Bool
	evidenceMu                   sync.Mutex
	evidenceIdentity             state.SSERecoveryEvidenceIdentity
	evidenceProcess              string
	evidenceRecorder             func(state.SSERecoveryEvidenceEvent) error
	evidenceOracleProvider       func(SyntheticUser) (*recovery.FixtureOracle, int, bool)
	formalSource                 SSEEvidenceSource
	evidenceRunStarted           bool
	evidenceFailed               bool
	evidenceErr                  error
	evidenceFailureClass         string
	evidenceFinalized            bool
	evidenceFinalizedSubscribers map[int]bool
	cursorMu                     sync.Mutex
	cursors                      map[int]RestoredCursor
	restoredCursors              map[int]RestoredCursor
}

// SSERecoveryOracleProvider returns an independently planned oracle only for a
// caller-controlled fixture. Ordinary soak callers leave it unset.
type SSERecoveryOracleProvider func(SyntheticUser) (*recovery.FixtureOracle, int, bool)

// ConfigureSSERecoveryEvidence explicitly enables secret-free lifecycle recording.
// The recorder owns signing and durable persistence; no signing key is retained by SSEPool.
func (p *SSEPool) ConfigureSSERecoveryEvidence(
	identity state.SSERecoveryEvidenceIdentity,
	processInstance string,
	recorder func(state.SSERecoveryEvidenceEvent) error,
	oracleProvider SSERecoveryOracleProvider,
) error {
	p.evidenceMu.Lock()
	defer p.evidenceMu.Unlock()
	if p.evidenceRunStarted {
		return errors.New("cannot configure SSE recovery evidence after pool start")
	}
	if recorder == nil || processInstance == "" || identity.CampaignID == "" {
		return errors.New("SSE recovery evidence requires identity, process instance, and recorder")
	}
	p.evidenceIdentity = identity
	p.evidenceProcess = processInstance
	p.evidenceRecorder = recorder
	p.evidenceOracleProvider = oracleProvider
	p.evidenceFinalizedSubscribers = make(map[int]bool)
	p.evidenceEnabled.Store(true)
	return nil
}

// SSERecoveryEvidenceError returns the in-process error that made diagnostic
// evidence incomplete. It is never serialized into the evidence ledger.
func (p *SSEPool) SSERecoveryEvidenceError() error {
	p.evidenceMu.Lock()
	defer p.evidenceMu.Unlock()
	return p.evidenceErr
}

func (p *SSEPool) recordRecoveryEvidence(
	idx int,
	user SyntheticUser,
	connectionID string,
	generation uint64,
	eventType string,
	outcome string,
	failureClass string,
	baselineSHA256 string,
) error {
	if !p.evidenceEnabled.Load() {
		return nil
	}
	p.evidenceMu.Lock()
	defer p.evidenceMu.Unlock()
	if p.evidenceFailed {
		return p.evidenceErr
	}
	event := state.SSERecoveryEvidenceEvent{
		EventType:       eventType,
		Identity:        p.evidenceIdentity,
		SubscriberID:    fmt.Sprintf("subscriber-%d", idx),
		PrincipalID:     user.UserID,
		TenantID:        user.TenantID,
		ProcessInstance: p.evidenceProcess,
		ConnectionID:    connectionID,
		Generation:      generation,
		Outcome:         outcome,
		FailureClass:    failureClass,
		BaselineSHA256:  baselineSHA256,
	}
	if err := p.evidenceRecorder(event); err != nil {
		p.evidenceFailed = true
		p.evidenceErr = err
		p.evidenceFailureClass = "persistence"
		return err
	}
	return nil
}

func (p *SSEPool) failRecoveryEvidence(err error, class string) {
	if err == nil || !p.evidenceEnabled.Load() {
		return
	}
	p.evidenceMu.Lock()
	defer p.evidenceMu.Unlock()
	if !p.evidenceFailed {
		p.evidenceFailed = true
		p.evidenceErr = err
		switch class {
		case "transport", "authorization", "baseline_mismatch", "canceled", "timeout", "persistence", "other":
			p.evidenceFailureClass = class
		default:
			p.evidenceFailureClass = "other"
		}
	}
}

func (p *SSEPool) finishRecoveryEvidence() {
	if !p.evidenceEnabled.Load() {
		return
	}
	p.evidenceMu.Lock()
	defer p.evidenceMu.Unlock()
	p.evidenceFinalized = !p.evidenceFailed && len(p.evidenceFinalizedSubscribers) == p.count
}

// Snapshot returns a secret-free copy of all SSE diagnostic counters and breakdowns.
func (p *SSEPool) Snapshot() SSESnapshot {
	p.diagMu.Lock()
	subByClass := make(map[string]int64, len(p.subFailuresByClass))
	for k, v := range p.subFailuresByClass {
		subByClass[k] = v
	}
	discByCause := make(map[string]int64, len(p.disconnectCauses))
	for k, v := range p.disconnectCauses {
		discByCause[k] = v
	}
	distBound := len(p.boundSubscribers)
	distDeliv := len(p.deliveredSubscribers)
	distTenants := len(p.deliveredTenants)
	p.diagMu.Unlock()

	p.evidenceMu.Lock()
	evidenceEnabled := p.evidenceEnabled.Load()
	evidenceFailed := p.evidenceFailed
	evidenceFinalized := p.evidenceFinalized
	evidenceFailureClass := p.evidenceFailureClass
	p.evidenceMu.Unlock()

	// Read recovery-event count before total delivery to avoid an inverted concurrent sample.
	duringRecovery := p.EventsDuringRecovery.Load()
	events := p.EventsRecv.Load()
	requests := p.ResyncRequests.Load()
	return SSESnapshot{
		ConnAttempts:                 p.ConnAttempts.Load(),
		ConnSuccess:                  p.ConnSuccess.Load(),
		SubSuccess:                   p.SubSuccess.Load(),
		DistinctSubscribersBound:     distBound,
		DistinctSubscribersDeliv:     distDeliv,
		DistinctTenantsDeliv:         distTenants,
		ActiveClients:                p.ActiveClients.Load(),
		SubFailures:                  p.SubFailures.Load(),
		SubFailuresByClass:           subByClass,
		DisconnectCauses:             discByCause,
		Reconnects:                   p.Reconnects.Load(),
		PlannedReconnects:            p.PlannedReconnects.Load(),
		PlannedReconnectOverlap:      p.PlannedReconnectOverlap.Load(),
		UnexpectedReconnects:         p.UnexpectedReconnects.Load(),
		EventsRecv:                   events,
		ReplayEventsRecv:             p.ReplayEventsRecv.Load(),
		ResyncRequests:               requests,
		ResyncCompleted:              p.ResyncCompleted.Load(),
		RecoveryEvidenceMode:         state.SSERecoveryEvidenceContainmentV1,
		UnknownOriginEvents:          events,
		EventsDuringRecovery:         duringRecovery,
		OutstandingResync:            requests,
		DuplicateEvents:              p.DuplicateEvents.Load(),
		MalformedEvents:              p.MalformedEvents.Load(),
		ConsecutiveAuthErrors:        p.ConsecutiveAuthErrors.Load(),
		RecoveryEvidenceEnabled:      evidenceEnabled,
		RecoveryEvidenceFailed:       evidenceFailed,
		RecoveryEvidenceFinalized:    evidenceFinalized,
		RecoveryEvidenceFailureClass: evidenceFailureClass,
	}
}

func (p *SSEPool) recordSubscriberBound(idx int) {
	p.diagMu.Lock()
	p.boundSubscribers[idx] = true
	p.diagMu.Unlock()
}

func (p *SSEPool) recordSubscriberDelivered(idx int, tenantID string) {
	p.diagMu.Lock()
	p.deliveredSubscribers[idx] = true
	if tenantID != "" {
		p.deliveredTenants[tenantID] = true
	}
	p.diagMu.Unlock()
}

func (p *SSEPool) recordSubFailure(class string) {
	p.SubFailures.Add(1)
	p.diagMu.Lock()
	p.subFailuresByClass[class]++
	p.diagMu.Unlock()
}

func (p *SSEPool) recordDisconnect(cause string) {
	p.diagMu.Lock()
	p.disconnectCauses[cause]++
	p.diagMu.Unlock()
}

func classifySSESubFailure(status int, err error) (class string, isAuthFailure bool) {
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return "timeout", false
		}
		var ne net.Error
		if errors.As(err, &ne) && ne.Timeout() {
			return "timeout", false
		}
		return "transport_error", false
	}
	switch {
	case status == http.StatusUnauthorized:
		return "401_unauthorized", true
	case status == http.StatusForbidden:
		return "403_forbidden", true
	case status == http.StatusNotFound:
		return "404_client_not_found", false
	case status == http.StatusTooManyRequests:
		return "429_rate_limited", false
	case status >= 500:
		return "5xx_server_error", false
	case status >= 400:
		return "other_4xx", false
	default:
		return fmt.Sprintf("unexpected_status_%d", status), false
	}
}

// DrainLeaks returns and clears accumulated secret-free SSE leak evidence records.
func (p *SSEPool) DrainLeaks() []state.LeakEvidence {
	p.leakMu.Lock()
	defer p.leakMu.Unlock()
	if len(p.leakEvents) == 0 {
		return nil
	}
	out := p.leakEvents
	p.leakEvents = nil
	return out
}

func (p *SSEPool) recordLeak(ev state.LeakEvidence) {
	p.Leaks.Add(1)
	p.leakMu.Lock()
	defer p.leakMu.Unlock()
	if len(p.leakEvents) < 500 {
		p.leakEvents = append(p.leakEvents, ev)
	}
}

// NewSSEPool creates a persistent SSE subscriber manager.
func NewSSEPool(baseURL string, fixtures *Fixtures, count int) *SSEPool {
	if count <= 0 {
		count = 8
	}
	return &SSEPool{
		baseURL:                 strings.TrimRight(baseURL, "/"),
		fixtures:                fixtures,
		client:                  NewHTTPClient(15 * time.Second),
		count:                   count,
		PlannedReconnectBaseTTL: 5 * time.Minute,
		BackoffBase:             1 * time.Second,
		BackoffMax:              15 * time.Second,
		subFailuresByClass:      make(map[string]int64),
		disconnectCauses:        make(map[string]int64),
		boundSubscribers:        make(map[int]bool),
		deliveredSubscribers:    make(map[int]bool),
		deliveredTenants:        make(map[string]bool),
	}
}

// Run launches persistent SSE subscribers until ctx is canceled.
func (p *SSEPool) Run(ctx context.Context) {
	p.evidenceMu.Lock()
	p.evidenceRunStarted = true
	p.evidenceMu.Unlock()
	var wg sync.WaitGroup
	for i := range p.count {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			p.runSubscriber(ctx, idx)
		}(i)
	}
	wg.Wait()
	p.finishRecoveryEvidence()
}

func newSSERecoveryConnectionID() (string, error) {
	var raw [16]byte
	if _, err := cryptorand.Read(raw[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(raw[:]), nil
}

func recoveryEvidenceFailureClass(status int, err error) string {
	if errors.Is(err, context.Canceled) {
		return "canceled"
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "timeout"
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return "timeout"
	}
	if err != nil {
		return "transport"
	}
	if status == http.StatusUnauthorized || status == http.StatusForbidden {
		return "authorization"
	}
	return "other"
}

func (p *SSEPool) nextBackoff(failures int) time.Duration {
	base := p.BackoffBase
	if base <= 0 {
		base = time.Second
	}
	capDur := p.BackoffMax
	if capDur <= 0 {
		capDur = 15 * time.Second
	}
	if failures <= 0 {
		return base
	}
	shift := min(failures-1, 6)
	d := base << shift
	if d > capDur || d <= 0 {
		d = capDur
	}
	return d
}

// RestoredCursor is a replay cursor restored from verified durable state. It is used only while the
// subscriber's principal and tenant are unchanged.
type RestoredCursor struct {
	PrincipalID string
	TenantID    string
	LastEventID string
}

// RestoreCursors installs verified restored cursors; it must be called before Run.
func (p *SSEPool) RestoreCursors(restored map[int]RestoredCursor) {
	p.cursorMu.Lock()
	defer p.cursorMu.Unlock()
	p.restoredCursors = restored
}

// CursorSnapshot returns the last client-confirmed replay cursor and scope of each subscriber.
func (p *SSEPool) CursorSnapshot() map[int]RestoredCursor {
	p.cursorMu.Lock()
	defer p.cursorMu.Unlock()
	out := make(map[int]RestoredCursor, len(p.cursors))
	for k, v := range p.cursors {
		out[k] = v
	}
	return out
}

func (p *SSEPool) setCursor(idx int, id string, user SyntheticUser) {
	p.cursorMu.Lock()
	defer p.cursorMu.Unlock()
	if p.cursors == nil {
		p.cursors = make(map[int]RestoredCursor)
	}
	p.cursors[idx] = RestoredCursor{PrincipalID: user.UserID, TenantID: user.TenantID, LastEventID: id}
}

func (p *SSEPool) restoredCursor(idx int, user SyntheticUser) string {
	p.cursorMu.Lock()
	defer p.cursorMu.Unlock()
	if r, ok := p.restoredCursors[idx]; ok && r.PrincipalID == user.UserID && r.TenantID == user.TenantID {
		delete(p.restoredCursors, idx) // consumed once; a later reset must not reuse it
		return r.LastEventID
	}
	return ""
}

// A capture-failure marker is a non-resumable boundary. Retain it until
// the server explicitly requires a baseline; a later normal frame cannot
// turn the unbacked history into a verified replay cursor.
func pinSSECaptureFailure(marker, candidate string) string {
	if marker != "" {
		return marker
	}
	_, suffix, _ := strings.Cut(candidate, "_j.")
	if strings.HasPrefix(suffix, "missing.") {
		return candidate
	}
	return ""
}

func (p *SSEPool) runSubscriber(ctx context.Context, idx int) {
	lastEventID := ""
	restoreOnce := true
	consecFailures := 0
	// Ordinary soak uses the generation fence without invoking diagnostic Verify.
	// Formal recovery remains outstanding until a continuous boundary is proven.
	var recoveryMachine recovery.Machine
	var evidenceGeneration atomic.Uint64
	lastEvidenceUser := SyntheticUser{}
	lastEvidenceConnection := ""
	hasEvidenceConnection := false
	formalState := &formalSubscriberState{}
	defer func() {
		if !p.evidenceEnabled.Load() || !hasEvidenceConnection {
			return
		}
		p.formalFinalize(idx, formalState)
		if evidenceGeneration.Load() > 0 && recoveryMachine.Snapshot().Pending {
			_ = p.recordRecoveryEvidence(idx, lastEvidenceUser, lastEvidenceConnection, evidenceGeneration.Load(),
				state.SSERecoveryEvidenceUnresolved, "unresolved", "", "")
		}
		if err := p.recordRecoveryEvidence(idx, lastEvidenceUser, lastEvidenceConnection, evidenceGeneration.Load(),
			state.SSERecoveryEvidenceFinalized, "ok", "", ""); err == nil {
			p.evidenceMu.Lock()
			p.evidenceFinalizedSubscribers[idx] = true
			p.evidenceMu.Unlock()
		}
	}()
	seenEventIDs := make(map[string]struct{})
	streamClient := &http.Client{Transport: p.client.Transport}
	successfulConnections := 0
	var scopeGenerationFloor uint64
	for ctx.Err() == nil {
		p.fixtures.mu.RLock()
		if len(p.fixtures.Users) == 0 {
			p.fixtures.mu.RUnlock()
			select {
			case <-ctx.Done():
				return
			case <-time.After(2 * time.Second):
				continue
			}
		}
		// Spread subscribers evenly across distinct tenants when count <= len(Users).
		userIdx := (idx * UsersPerTenant) % len(p.fixtures.Users)
		if idx >= len(p.fixtures.Users)/UsersPerTenant && UsersPerTenant > 0 {
			userIdx = idx % len(p.fixtures.Users)
		}
		user := p.fixtures.Users[userIdx]
		p.fixtures.mu.RUnlock()
		if restoreOnce {
			restoreOnce = false
			if cursor := p.restoredCursor(idx, user); cursor != "" {
				lastEventID = cursor // verified durable state: resume replay from the confirmed cursor
				p.setCursor(idx, cursor, user)
			}
		}

		baseTTL := p.PlannedReconnectBaseTTL
		if baseTTL <= 0 {
			baseTTL = 5 * time.Minute
		}
		connTTL := baseTTL + time.Duration(idx%4)*(baseTTL/5)
		connCtx, connCancel := context.WithTimeout(ctx, connTTL)
		scope := recovery.Scope{Principal: user.UserID, Tenant: user.TenantID, Token: user.Token}
		session, scopeChanged := recoveryMachine.Connect(connCtx, scope)
		if scopeChanged {
			p.resetFormalScope(idx, formalState)
			scopeGenerationFloor = recoveryMachine.Snapshot().Generation
			recoveryMachine.RetirePreviousScope(session)
			lastEventID = ""
			p.setCursor(idx, "", user)
			clear(seenEventIDs)
		}
		connectionID := ""
		if p.evidenceEnabled.Load() {
			var idErr error
			connectionID, idErr = newSSERecoveryConnectionID()
			if idErr != nil {
				p.failRecoveryEvidence(idErr, "other")
			} else {
				lastEvidenceUser = user
				lastEvidenceConnection = connectionID
				hasEvidenceConnection = true
				initialGeneration := recoveryMachine.Snapshot().Generation
				if initialGeneration <= scopeGenerationFloor {
					initialGeneration = 0
				}
				evidenceGeneration.Store(initialGeneration)
				_ = p.recordRecoveryEvidence(idx, user, connectionID, initialGeneration,
					state.SSERecoveryEvidenceConnectionAttempted, "", "", "")
			}
		}
		req, err := http.NewRequestWithContext(connCtx, http.MethodGet, p.baseURL+"/api/realtime", nil)
		if err != nil {
			// Unreachable with a validated base URL; keep the attempt terminal anyway.
			_ = p.recordRecoveryEvidence(idx, user, connectionID, evidenceGeneration.Load(),
				state.SSERecoveryEvidenceConnectionFailed, "failed", "other", "")
			connCancel()
			recoveryMachine.Disconnect(session)
			return
		}
		if !recoveryMachine.Snapshot().Pending && lastEventID != "" {
			req.Header.Set("Last-Event-ID", lastEventID)
		}

		p.ConnAttempts.Add(1)
		resp, err := streamClient.Do(req)
		if err != nil || resp == nil || resp.StatusCode != http.StatusOK {
			status := 0
			if resp != nil {
				status = resp.StatusCode
			}
			failureClass := recoveryEvidenceFailureClass(status, err)
			outcome := "failed"
			failureEvent := state.SSERecoveryEvidenceConnectionFailed
			switch failureClass {
			case "timeout":
				outcome = "timeout"
				failureEvent = state.SSERecoveryEvidenceTimedOut
			case "canceled":
				outcome = "canceled"
				failureEvent = state.SSERecoveryEvidenceCanceled
			}
			_ = p.recordRecoveryEvidence(idx, user, connectionID, evidenceGeneration.Load(),
				failureEvent, outcome, failureClass, "")
			if resp != nil {
				_ = resp.Body.Close()
			}
			connCancel()
			if evidenceGeneration.Load() > 0 && recoveryMachine.Snapshot().Pending {
				_ = p.recordRecoveryEvidence(idx, user, connectionID, evidenceGeneration.Load(),
					state.SSERecoveryEvidenceUnresolved, "unresolved", "", "")
			}
			recoveryMachine.Disconnect(session)
			consecFailures++
			p.recordDisconnect("connect_failed")
			formalState.diagnosticPredecessor = nil
			p.formalFinalize(idx, formalState)
			p.Reconnects.Add(1)
			p.UnexpectedReconnects.Add(1)
			select {
			case <-ctx.Done():
				return
			case <-time.After(p.nextBackoff(consecFailures)):
				continue
			}
		}
		p.ConnSuccess.Add(1)
		connectedEvent := state.SSERecoveryEvidenceConnected
		if successfulConnections > 0 {
			connectedEvent = state.SSERecoveryEvidenceReconnected
		}
		successfulConnections++
		_ = p.recordRecoveryEvidence(idx, user, connectionID, evidenceGeneration.Load(), connectedEvent, "ok", "", "")

		var fc *formalCapture
		if p.formalEnabled() {
			cursor := req.Header.Get("Last-Event-ID")
			fc = &formalCapture{usedCursor: cursor != "", requestedCursor: cursor}
		}
		const maxSSEFrame = 512 * 1024
		scanner := bufio.NewScanner(resp.Body)
		scanner.Buffer(make([]byte, 32*1024), maxSSEFrame)
		var subscribed atomic.Bool
		var subFailed atomic.Bool
		subIssued := false
		var subWG sync.WaitGroup
		var verifyWG sync.WaitGroup
		// Serialize bind acknowledgment with resync generation publication.
		// The ledger must declare a generation before any event references it.
		var recoveryTransitionMu sync.Mutex
		var verifyMu sync.Mutex
		verifyStarted := make(map[uint64]bool)
		var pendingEvent, pendingID string
		var bindPendingCursor, captureFailureMarker string
		var cursorBlocked bool
		var pendingData strings.Builder
		var frameErr error
		var discMu sync.Mutex
		disconnectCause := ""
		setDisconnectCause := func(c string) {
			discMu.Lock()
			if disconnectCause == "" {
				disconnectCause = c
			}
			discMu.Unlock()
		}
		tryVerify := func() {
			if !p.evidenceEnabled.Load() || !subscribed.Load() {
				return
			}
			p.evidenceMu.Lock()
			oracleProvider := p.evidenceOracleProvider
			p.evidenceMu.Unlock()
			if oracleProvider == nil {
				return
			}
			snapshot := recoveryMachine.Snapshot()
			if !snapshot.Pending || snapshot.Generation == 0 {
				return
			}
			generation := snapshot.Generation
			verifyMu.Lock()
			if verifyStarted[generation] {
				verifyMu.Unlock()
				return
			}
			verifyStarted[generation] = true
			verifyMu.Unlock()
			oracle, perPage, ok := oracleProvider(user)
			if !ok || oracle == nil || perPage <= 0 {
				return
			}
			verifyWG.Add(1)
			go func() {
				defer verifyWG.Done()
				if err := p.recordRecoveryEvidence(idx, user, connectionID, generation,
					state.SSERecoveryEvidenceVerificationStarted, "", "", ""); err != nil {
					return
				}
				diagnostic, verifyErr := recoveryMachine.Verify(connCtx, session, oracle, p.client, p.baseURL, perPage)
				outcome, failureClass, baselineHash := "ok", "", ""
				if verifyErr != nil {
					outcome = "failed"
					failureClass = recoveryEvidenceFailureClass(0, verifyErr)
				} else if raw, marshalErr := json.Marshal(diagnostic.Baseline); marshalErr == nil {
					sum := sha256.Sum256(raw)
					baselineHash = hex.EncodeToString(sum[:])
				} else {
					outcome = "failed"
					failureClass = "other"
				}
				_ = p.recordRecoveryEvidence(idx, user, connectionID, generation,
					state.SSERecoveryEvidenceVerificationResult, outcome, failureClass, baselineHash)
				switch failureClass {
				case "canceled":
					_ = p.recordRecoveryEvidence(idx, user, connectionID, generation,
						state.SSERecoveryEvidenceCanceled, "canceled", failureClass, "")
				case "timeout":
					_ = p.recordRecoveryEvidence(idx, user, connectionID, generation,
						state.SSERecoveryEvidenceTimedOut, "timeout", failureClass, "")
				}
			}()
		}

		for scanner.Scan() {
			if subFailed.Load() {
				break
			}

			line := scanner.Text()
			if line != "" {
				field, value, _ := strings.Cut(line, ":")
				value = strings.TrimPrefix(value, " ")
				switch field {
				case "id":
					pendingID = value
				case "event":
					pendingEvent = value
				case "data":
					if pendingData.Len()+len(value)+1 > maxSSEFrame {
						frameErr = errors.New("SSE frame exceeds size limit")
					} else {
						pendingData.WriteString(value)
						pendingData.WriteByte('\n')
					}
				}
				if frameErr != nil {
					p.MalformedEvents.Add(1)
					break
				}
				continue
			}
			// A complete data line at EOF is not a received SSE event without its blank terminator.
			curEvent, curID := pendingEvent, pendingID
			pendingEvent, pendingID = "", ""
			if pendingData.Len() == 0 {
				continue
			}
			payload := pendingData.String()
			pendingData.Reset()
			if fc != nil {
				fc.add(curID, curEvent, strings.TrimSuffix(payload, "\n"))
			}
			if curEvent == "PB_CONNECT" && !subIssued {
				var d struct {
					ClientId string `json:"clientId"`
				}
				if json.Unmarshal([]byte(payload), &d) == nil && d.ClientId != "" {
					subIssued = true
					clientID := d.ClientId
					// Issue POST /api/realtime concurrently so server replay events written during
					// subscription binding can be drained without TCP buffer deadlock, and so
					// ActiveClients / subscription rejection are reflected immediately.
					subWG.Add(1)
					go func() {
						defer subWG.Done()
						st, _, sErr := DoJSON(connCtx, p.client, http.MethodPost, p.baseURL+"/api/realtime", user.Token, map[string]any{
							"clientId":      clientID,
							"subscriptions": []string{SoakItemsCollection},
						})
						if sErr != nil || st != http.StatusNoContent {
							class, isAuth := classifySSESubFailure(st, sErr)
							p.recordSubFailure(class)
							if isAuth {
								p.ConsecutiveAuthErrors.Add(1)
							}
							recoveryMachine.Invalidate(session)
							subFailed.Store(true)
							setDisconnectCause("subscription_rejected")
							connCancel()
							return
						}
						// A response from an already canceled session must
						// not acknowledge provisional frames in that session.
						recoveryTransitionMu.Lock()
						defer recoveryTransitionMu.Unlock()
						if !recoveryMachine.Acknowledge(session) {
							subFailed.Store(true)
							setDisconnectCause("subscription_rejected")
							connCancel()
							return
						}
						if subscribed.CompareAndSwap(false, true) {
							_ = p.recordRecoveryEvidence(idx, user, connectionID, evidenceGeneration.Load(),
								state.SSERecoveryEvidenceSubscribed, "ok", "", "")
							p.ConsecutiveAuthErrors.Store(0)
							p.SubSuccess.Add(1)
							p.ActiveClients.Add(1)
							p.recordSubscriberBound(idx)
							if fc != nil {
								fc.subscribed = true
								if formalState.recoveryGen != 0 && !fc.usedCursor {
									// The recovery baseline is read only after the bind response.
									fc.startBaseline(connCtx, p.client, p.baseURL, user.Token)
								}
							}
							tryVerify()
						}
					}()
				} else {
					p.recordSubFailure("pb_connect_missing")
					subFailed.Store(true)
					setDisconnectCause("subscription_rejected")
					connCancel()
					break
				}
				continue
			}
			if curEvent == "PB_RESYNC_REQUIRED" {
				log.Printf("[soak] SSE subscriber-%d: the server required a resynchronization (cursor sent %q): %s", idx, req.Header.Get("Last-Event-ID"), strings.TrimSpace(payload))
				recoveryTransitionMu.Lock()
				if recoveryMachine.Require(session) {
					p.ResyncRequests.Add(1)
					generation := recoveryMachine.Snapshot().Generation
					// A repeated control frame supersedes the previous generation;
					// close it explicitly so finalization can account for it.
					if previous := evidenceGeneration.Load(); previous > 0 && previous != generation {
						_ = p.recordRecoveryEvidence(idx, user, connectionID, previous,
							state.SSERecoveryEvidenceUnresolved, "unresolved", "", "")
					}
					_ = p.recordRecoveryEvidence(idx, user, connectionID, generation,
						state.SSERecoveryEvidenceResyncRequired, "", "", "")
					evidenceGeneration.Store(generation)
					tryVerify()
				}
				recoveryTransitionMu.Unlock()
				lastEventID, bindPendingCursor, captureFailureMarker = "", "", ""
				p.setCursor(idx, "", user)
				if fc != nil {
					// Formal recovery runs on a fresh connection without a replay cursor.
					fc.resync = true
					setDisconnectCause("resync_recovery")
					connCancel()
				}
				continue
			}
			if curEvent == "PB_CONNECT" || strings.HasPrefix(curEvent, "PB_") {
				continue
			}

			// Count ONLY valid application record events (never control messages or malformed frames).
			var evt struct {
				Action string `json:"action"`
				Record struct {
					ID       string `json:"id"`
					TenantID string `json:"tenant_id"`
				} `json:"record"`
			}
			if uErr := json.Unmarshal([]byte(payload), &evt); uErr != nil ||
				(evt.Action != "create" && evt.Action != "update" && evt.Action != "delete") ||
				evt.Record.ID == "" || curEvent != SoakItemsCollection || (fc != nil && (curID == "" || evt.Record.TenantID == "")) {
				p.MalformedEvents.Add(1)
				cursorBlocked = true
				if fc != nil {
					fc.truncated = true // this connection cannot establish formal coverage
					frameErr = errors.New("invalid application SSE frame")
					connCancel()
					break
				}
				continue
			}
			if curID != "" {
				if _, dup := seenEventIDs[curID]; dup {
					p.DuplicateEvents.Add(1)
				} else {
					if len(seenEventIDs) >= 2000 {
						clear(seenEventIDs)
					}
					seenEventIDs[curID] = struct{}{}
				}
			}
			p.EventsRecv.Add(1)
			p.recordSubscriberDelivered(idx, evt.Record.TenantID)
			// The wire record frame has no trustworthy replay/live discriminator.
			// All such frames are unknown-origin delivery, not verified replay.
			duringRecovery := recoveryMachine.Observe(session)
			if duringRecovery {
				p.EventsDuringRecovery.Add(1)
			}
			// The stream can deliver before the subscribe POST returns. Keep those
			// frames, but never advance a cursor on an unacknowledged binding.
			if evt.Record.TenantID != "" && evt.Record.TenantID != user.TenantID {
				p.recordLeak(state.LeakEvidence{
					TimestampUTC:   time.Now().UTC().Format(time.RFC3339Nano),
					Channel:        "sse",
					Operation:      "sse_event",
					Collection:     SoakItemsCollection,
					Event:          curEvent,
					EventID:        curID,
					ExpectedTenant: user.TenantID,
					ActualTenant:   evt.Record.TenantID,
					RecordID:       evt.Record.ID,
				})
				cursorBlocked = true
				if fc != nil {
					fc.truncated = true
					frameErr = errors.New("application SSE frame outside subscriber tenant")
					connCancel()
					break
				}
			}
			if !duringRecovery && !cursorBlocked && curID != "" {
				captureFailureMarker = pinSSECaptureFailure(captureFailureMarker, curID)
				if captureFailureMarker != "" {
					curID = captureFailureMarker
				}
				if subscribed.Load() {
					lastEventID, bindPendingCursor = curID, ""
					p.setCursor(idx, curID, user)
					if captureFailureMarker != "" {
						setDisconnectCause("journal_capture_missing")
						connCancel()
						break
					}
				} else {
					bindPendingCursor = curID
				}
			}
		}

		scanErr := errors.Join(frameErr, scanner.Err())
		_ = resp.Body.Close()
		planned := ctx.Err() == nil && errors.Is(connCtx.Err(), context.DeadlineExceeded) && !subFailed.Load() && subscribed.Load()
		connCancel()
		recoveryMachine.Disconnect(session)
		subWG.Wait()
		verifyWG.Wait()
		if subscribed.Load() && bindPendingCursor != "" {
			lastEventID = bindPendingCursor
			p.setCursor(idx, lastEventID, user)
		}
		generation := evidenceGeneration.Load()
		if generation > 0 && recoveryMachine.Snapshot().Pending {
			_ = p.recordRecoveryEvidence(idx, user, connectionID, generation,
				state.SSERecoveryEvidenceUnresolved, "unresolved", "", "")
		}
		if subscribed.Load() {
			p.ActiveClients.Add(-1)
			consecFailures = 0
		}

		discMu.Lock()
		cause := disconnectCause
		discMu.Unlock()
		if cause == "" {
			switch {
			case ctx.Err() != nil:
				cause = "context_canceled"
			case planned:
				cause = "planned_ttl_reconnect"
			case !subIssued:
				p.recordSubFailure("pb_connect_missing")
				cause = "subscription_rejected"
			case scanErr != nil:
				cause = "stream_read_error"
			default:
				cause = "stream_eof"
			}
		}
		p.recordDisconnect(cause)
		disconnectOutcome, disconnectClass := "ok", ""
		if ctx.Err() != nil {
			_ = p.recordRecoveryEvidence(idx, user, connectionID, generation,
				state.SSERecoveryEvidenceCanceled, "canceled", "canceled", "")
		} else if !planned && scanErr != nil {
			// The connection was established before this read failure, so its
			// terminal event must be a failure-classified disconnect rather than
			// a second connect attempt.
			disconnectClass = recoveryEvidenceFailureClass(0, scanErr)
			disconnectOutcome = "failed"
			switch disconnectClass {
			case "timeout":
				disconnectOutcome = "timeout"
			case "canceled":
				disconnectOutcome = "canceled"
			}
		}
		_ = p.recordRecoveryEvidence(idx, user, connectionID, generation,
			state.SSERecoveryEvidenceDisconnected, disconnectOutcome, disconnectClass, "")
		if fc != nil {
			fc.committedCursor = lastEventID
		}
		p.formalConnectionEnded(idx, user, connectionID, generation, planned, fc, formalState)
		if proof := formalState.resume; proof != nil {
			formalState.resume = nil
			if cursor, ok := recoveryMachine.CompleteFormal(formalState.recoveryGen, scope, *proof); ok {
				formalState.recoveryGen = 0
				lastEventID = cursor
				p.setCursor(idx, cursor, user)
			}
		}

		if ctx.Err() == nil {
			p.Reconnects.Add(1)
			if planned {
				p.PlannedReconnects.Add(1)
				if p.ActiveClients.Load() > 0 {
					p.PlannedReconnectOverlap.Add(1)
				}
				// Brief pause before planned reconnect so writes occur during disconnect to exercise Last-Event-ID replay.
				select {
				case <-ctx.Done():
					return
				case <-time.After(1 * time.Second):
				}
			} else {
				consecFailures++
				p.UnexpectedReconnects.Add(1)
				select {
				case <-ctx.Done():
					return
				case <-time.After(p.nextBackoff(consecFailures)):
				}
			}
		}
	}
}

func (r *Runner) returnID(tenantID, id string) {
	if id == "" {
		return
	}
	r.recentMu.Lock()
	defer r.recentMu.Unlock()
	list := r.recentIDs[tenantID]
	if len(list) >= 200 {
		list = list[1:]
	}
	r.recentIDs[tenantID] = append(list, id)
}

// checkoutID removes one ID exclusively from the pool so two goroutines never race
// concurrent updates/deletes on the same record.
func (r *Runner) checkoutID(tenantID string) string {
	r.recentMu.Lock()
	defer r.recentMu.Unlock()
	list := r.recentIDs[tenantID]
	if len(list) == 0 {
		return ""
	}
	id := list[len(list)-1]
	r.recentIDs[tenantID] = list[:len(list)-1]
	return id
}

func classifyNetErr(kind OpKind, d time.Duration, httpAtt, httpOK int, err error) OpOutcome {
	timeout := errors.Is(err, context.DeadlineExceeded)
	if !timeout {
		var ne net.Error
		if errors.As(err, &ne) && ne.Timeout() {
			timeout = true
		}
	}
	if errors.Is(err, context.Canceled) {
		return OpOutcome{Kind: kind, Latency: d, HTTPAttempted: httpAtt, HTTPSucceeded: httpOK, GenFailure: true, Err: err}
	}
	return OpOutcome{Kind: kind, Latency: d, HTTPAttempted: httpAtt, HTTPSucceeded: httpOK, AppFailure: true, Timeout: timeout, TransportErr: !timeout, Err: err}
}

// PercentileMs computes the p-th percentile in milliseconds from a slice of durations.
func PercentileMs(samples []time.Duration, p float64) float64 {
	if len(samples) == 0 {
		return 0
	}
	cp := make([]time.Duration, len(samples))
	copy(cp, samples)
	slices.Sort(cp)
	idx := int(math.Ceil(float64(len(cp))*p/100.0)) - 1
	if idx < 0 {
		idx = 0
	}
	if idx >= len(cp) {
		idx = len(cp) - 1
	}
	return math.Round(float64(cp[idx].Microseconds())/1000.0*1000) / 1000
}

// MakeVector generates a deterministic unit-like vector of length dims.
func MakeVector(seed, dims int) []float64 {
	if dims <= 0 {
		dims = 128
	}
	v := make([]float64, dims)
	for d := range dims {
		v[d] = math.Round(math.Sin(float64(seed)*0.017+float64(d+1)*0.19)*100000) / 100000
	}
	return v
}

func sha256Hex(s string) string {
	return sha256HexBytes([]byte(s))
}

func sha256HexBytes(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}
