package recovery

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync"
	"testing"
	"time"
)

func record(id, tenant string) Record {
	return Record{ID: id, Tenant: tenant, Owner: "owner", OpID: "op-" + id, Title: "title", Checksum: "checksum", Amount: 10.5, Seq: 1, Category: "cat", Body: "body"}
}

func TestFixtureOraclePagination(t *testing.T) {
	scope := Scope{Principal: "user-a", Tenant: "a", Token: "token-a"}
	planned := []Record{record("a1", "a"), record("a2", "a")}
	for _, tc := range []string{"exact", "missing", "unexpected", "duplicate", "state", "foreign", "pagination", "auth", "malformed", "missing_field", "timeout", "boundary", "rotated_token"} {
		t.Run(tc, func(t *testing.T) {
			oracle, err := NewFixtureOracle(scope, planned)
			if err != nil {
				t.Fatal(err)
			}
			caller := scope
			if tc == "boundary" {
				if err := oracle.Invalidate(context.Background()); err != nil {
					t.Fatal(err)
				}
			}
			if tc == "rotated_token" {
				caller.Token = "changed"
			}
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/api/collections/soak_items/records" || r.Header.Get("Authorization") != scope.Token || r.URL.Query().Get("sort") != "id" || r.URL.Query().Get("perPage") != "1" || r.URL.Query().Get("filter") != "" {
					t.Error("incorrect authenticated request")
					w.WriteHeader(400)
					return
				}
				p, _ := strconv.Atoi(r.URL.Query().Get("page"))
				if p < 1 || p > 2 {
					t.Error("unexpected page")
					w.WriteHeader(400)
					return
				}
				if tc == "auth" {
					w.WriteHeader(http.StatusForbidden)
					return
				}
				if tc == "timeout" {
					<-r.Context().Done()
					return
				}
				actual := planned[p-1]
				items := []any{actual}
				pages := 2
				total := 2
				if p == 2 {
					switch tc {
					case "missing":
						items = []any{}
					case "unexpected":
						actual.ID = "a3"
						items = []any{actual}
					case "duplicate":
						items = []any{planned[0]}
					case "state":
						actual.Body = "incorrect"
						items = []any{actual}
					case "foreign":
						actual.Tenant = "b"
						items = []any{actual}
					case "pagination":
						pages = 1
					case "malformed":
						items = []any{"bad"}
					case "missing_field":
						raw, _ := json.Marshal(actual)
						var fields map[string]any
						_ = json.Unmarshal(raw, &fields)
						delete(fields, "body")
						items = []any{fields}
					}
				}
				if err := json.NewEncoder(w).Encode(map[string]any{"page": p, "perPage": 1, "totalPages": pages, "totalItems": total, "items": items}); err != nil && r.Context().Err() == nil {
					t.Error(err)
				}
			}))
			defer srv.Close()
			client := srv.Client()
			if tc == "timeout" {
				client.Timeout = 50 * time.Millisecond
			}
			evidence, err := oracle.Verify(context.Background(), client, srv.URL, caller, 1)
			if tc == "exact" {
				if err != nil || evidence.Pages != 2 || len(evidence.Records) != 2 || evidence.Epoch != 1 || evidence.Records[1] != planned[1] {
					t.Fatalf("valid fixture failed: %+v %v", evidence, err)
				}
				return
			}
			if err == nil || len(evidence.Records) != 0 || evidence.Epoch != 0 {
				t.Fatalf("invalid baseline accepted: %+v %v", evidence, err)
			}
		})
	}
}

func TestFixtureOracleMutationBoundary(t *testing.T) {
	scope := Scope{Principal: "user-a", Tenant: "a", Token: "token-a"}
	old := record("a1", "a")
	next := old
	next.Title = "new title"
	oracle, err := NewFixtureOracle(scope, []Record{old})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	entered := make(chan struct{})
	release := make(chan struct{})
	mutating := make(chan struct{})
	mutated := make(chan struct{})
	result := make(chan error, 1)
	mutationResult := make(chan error, 1)
	actual := old
	var actualMu sync.Mutex
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-mutated:
		default:
			close(entered)
			select {
			case <-release:
			case <-r.Context().Done():
				return
			}
		}
		actualMu.Lock()
		defer actualMu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{"page": 1, "perPage": 1, "totalPages": 1, "totalItems": 1, "items": []Record{actual}})
	}))
	defer srv.Close()
	go func() {
		e, err := oracle.Verify(ctx, srv.Client(), srv.URL, scope, 1)
		if err == nil && (e.Epoch != 1 || e.Records[0] != old) {
			err = errors.New("wrong initial epoch")
		}
		result <- err
	}()
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	go func() {
		close(mutating)
		mutationResult <- oracle.ApplyMutation(ctx, []Record{next}, func(context.Context) error {
			actualMu.Lock()
			actual = next
			actualMu.Unlock()
			close(mutated)
			return nil
		})
	}()
	<-mutating
	select {
	case <-mutated:
		t.Fatal("mutation crossed baseline boundary")
	default:
	}
	close(release)
	if err := <-result; err != nil {
		t.Fatal(err)
	}
	if err := <-mutationResult; err != nil {
		t.Fatal(err)
	}
	e, err := oracle.Verify(ctx, srv.Client(), srv.URL, scope, 1)
	if err != nil || e.Epoch != 2 || e.Records[0] != next {
		t.Fatalf("wrong postmutation baseline: %+v %v", e, err)
	}
	if err := oracle.ApplyMutation(ctx, []Record{old}, func(context.Context) error { return fmt.Errorf("ambiguous commit") }); err == nil {
		t.Fatal("expected mutation failure")
	}
	if _, err := oracle.Verify(ctx, srv.Client(), srv.URL, scope, 1); err == nil {
		t.Fatal("invalidated oracle accepted")
	}
}
