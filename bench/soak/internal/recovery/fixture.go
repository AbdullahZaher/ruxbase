// Package recovery contains bounded diagnostic helpers, not formal SSE evidence.
package recovery

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const maxFixtureRecords = 10000
const maxPageBytes = 2 << 20

// Scope binds the fixture to one principal, tenant and exact credential.
// Never serialize Scope: Token is secret.
type Scope struct {
	Principal string `json:"principal"`
	Tenant    string `json:"tenant"`
	Token     string `json:"-"`
}

// Record is the complete controlled mutable soak_items fixture projection.
// Server-generated timestamps and collection metadata are outside this scope.
type Record struct {
	ID         string  `json:"id"`
	Tenant     string  `json:"tenant_id"`
	Owner      string  `json:"owner"`
	OpID       string  `json:"op_id"`
	Category   string  `json:"category"`
	Seq        float64 `json:"seq"`
	Amount     float64 `json:"amount"`
	Title      string  `json:"title"`
	Body       string  `json:"body"`
	Checksum   string  `json:"checksum"`
	Attachment string  `json:"attachment"`
}

// Evidence is diagnostic only. It records the observed inventory, not a
// consistent server snapshot or proof of lossless SSE delivery.
type Evidence struct {
	Principal string
	Tenant    string
	Epoch     uint64
	Pages     int
	Duration  time.Duration
	Records   []Record
}

// FixtureOracle is valid only in an isolated fixture where ALL writes and
// authorization changes are controlled by the diagnostic. It is deliberately
// not wired into ordinary soak campaigns. The lock does not fence external
// database/API writers or prove absence of external changes.
type FixtureOracle struct {
	gate     chan struct{}
	scope    Scope
	expected map[string]Record
	epoch    uint64
	invalid  bool
}

func inventory(scope Scope, records []Record) (map[string]Record, error) {
	if scope.Principal == "" || scope.Tenant == "" || scope.Token == "" || len(records) > maxFixtureRecords {
		return nil, errors.New("invalid fixture scope or inventory size")
	}
	out := make(map[string]Record, len(records))
	for _, record := range records {
		if record.ID == "" || record.Tenant != scope.Tenant || record.Owner == "" || record.OpID == "" || record.Checksum == "" {
			return nil, errors.New("invalid fixture record identity or scope")
		}
		if _, exists := out[record.ID]; exists {
			return nil, errors.New("duplicate expected record")
		}
		out[record.ID] = record
	}
	return out, nil
}

// NewFixtureOracle accepts an independently planned inventory, never one
// obtained from the client baseline GET being verified.
func NewFixtureOracle(scope Scope, records []Record) (*FixtureOracle, error) {
	expected, err := inventory(scope, records)
	if err != nil {
		return nil, err
	}
	return &FixtureOracle{gate: make(chan struct{}, 1), scope: scope, expected: expected, epoch: 1}, nil
}

func (o *FixtureOracle) acquire(ctx context.Context) error {
	if o == nil || o.gate == nil {
		return errors.New("fixture boundary unavailable")
	}
	select {
	case o.gate <- struct{}{}:
		if err := ctx.Err(); err != nil {
			<-o.gate
			return err
		}
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// ApplyMutation holds the same boundary as the paginated read. The caller
// supplies the planned complete next inventory and must execute every fixture
// mutation through this method. Any failed/ambiguous mutation poisons the oracle.
func (o *FixtureOracle) ApplyMutation(ctx context.Context, next []Record, mutate func(context.Context) error) error {
	if err := o.acquire(ctx); err != nil {
		return err
	}
	defer func() { <-o.gate }()
	if o.invalid {
		return errors.New("fixture boundary invalidated")
	}
	planned, err := inventory(o.scope, next)
	if err != nil || mutate == nil {
		return errors.New("invalid planned mutation")
	}
	o.invalid = true
	if err := mutate(ctx); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	o.expected = planned
	o.epoch++
	o.invalid = false
	return nil
}

// Invalidate fences subsequent verification after an authorization change or
// any externally observed write. A fresh controlled fixture is required.
func (o *FixtureOracle) Invalidate(ctx context.Context) error {
	if err := o.acquire(ctx); err != nil {
		return err
	}
	defer func() { <-o.gate }()
	o.invalid = true
	return nil
}

// Verify authenticates each unfiltered page with the fixture principal and
// compares the exact projected state against the independently planned map.
// No evidence is returned unless all pages and the boundary are verified.
func (o *FixtureOracle) Verify(ctx context.Context, client *http.Client, baseURL string, scope Scope, perPage int) (Evidence, error) {
	return o.verify(ctx, client, baseURL, scope, perPage, nil)
}

// verify optionally commits diagnostic evidence while the controlled fixture
// boundary is still held. The callback must not acquire the oracle again.
func (o *FixtureOracle) verify(ctx context.Context, client *http.Client, baseURL string, scope Scope, perPage int, accept func(context.Context, Evidence) error) (Evidence, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := o.acquire(ctx); err != nil {
		return Evidence{}, err
	}
	defer func() { <-o.gate }()
	if o.invalid || scope != o.scope || client == nil || perPage < 1 || perPage > 100 {
		return Evidence{}, errors.New("fixture boundary, principal or page size invalid")
	}
	base, err := url.Parse(baseURL)
	if err != nil || (base.Scheme != "http" && base.Scheme != "https") || base.Host == "" || base.User != nil || base.RawQuery != "" || base.Fragment != "" {
		return Evidence{}, errors.New("invalid fixture endpoint")
	}
	// Never send fixture credentials to a redirect destination.
	hc := &http.Client{Transport: client.Transport, Timeout: client.Timeout, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	start := time.Now()
	count := len(o.expected)
	pages := (count + perPage - 1) / perPage
	observed := make([]Record, 0, count)
	seen := make(map[string]bool, count)
	previous := ""
	for page := 1; page <= max(1, pages); page++ {
		q := url.Values{"page": {fmt.Sprint(page)}, "perPage": {fmt.Sprint(perPage)}, "sort": {"id"}}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(baseURL, "/")+"/api/collections/soak_items/records?"+q.Encode(), nil)
		if err != nil {
			return Evidence{}, errors.New("invalid fixture request")
		}
		req.Header.Set("Authorization", scope.Token)
		response, err := hc.Do(req)
		if err != nil {
			return Evidence{}, fmt.Errorf("fixture page %d transport failure: %w", page, err)
		}
		raw, err := io.ReadAll(io.LimitReader(response.Body, maxPageBytes+1))
		_ = response.Body.Close()
		if err != nil || len(raw) > maxPageBytes || response.StatusCode != http.StatusOK {
			return Evidence{}, fmt.Errorf("fixture page %d unreadable or status %d", page, response.StatusCode)
		}
		var listing struct {
			Page       *int              `json:"page"`
			PerPage    *int              `json:"perPage"`
			TotalItems *int              `json:"totalItems"`
			TotalPages *int              `json:"totalPages"`
			Items      []json.RawMessage `json:"items"`
		}
		if json.Unmarshal(raw, &listing) != nil || listing.Page == nil || listing.PerPage == nil || listing.TotalItems == nil || listing.TotalPages == nil || listing.Items == nil {
			return Evidence{}, errors.New("malformed fixture page")
		}
		if *listing.Page != page || *listing.PerPage != perPage || *listing.TotalItems != count || *listing.TotalPages != pages || len(listing.Items) != min(perPage, count-(page-1)*perPage) {
			return Evidence{}, errors.New("incomplete or inconsistent fixture pagination")
		}
		for _, item := range listing.Items {
			var fields map[string]json.RawMessage
			var actual Record
			if json.Unmarshal(item, &fields) != nil || json.Unmarshal(item, &actual) != nil {
				return Evidence{}, errors.New("malformed fixture record")
			}
			for _, key := range []string{"id", "tenant_id", "owner", "op_id", "category", "seq", "amount", "title", "body", "checksum", "attachment"} {
				if value, exists := fields[key]; !exists || string(value) == "null" {
					return Evidence{}, errors.New("missing fixture record field")
				}
			}
			expected, exists := o.expected[actual.ID]
			if !exists || seen[actual.ID] || actual.ID <= previous || actual.Tenant != scope.Tenant || actual != expected {
				return Evidence{}, errors.New("duplicate, unexpected, out-of-order, unauthorized or mismatched fixture record")
			}
			seen[actual.ID] = true
			previous = actual.ID
			observed = append(observed, actual)
		}
	}
	if err := ctx.Err(); err != nil {
		return Evidence{}, err
	}
	if len(observed) != count {
		return Evidence{}, errors.New("missing fixture records")
	}
	evidence := Evidence{Principal: scope.Principal, Tenant: scope.Tenant, Epoch: o.epoch, Pages: max(1, pages), Duration: time.Since(start), Records: observed}
	if accept != nil {
		if err := accept(ctx, evidence); err != nil {
			return Evidence{}, err
		}
	}
	return evidence, nil
}
