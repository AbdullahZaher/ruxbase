package core

import "testing"

func TestNewRecordFieldResolverLazyStaticRequestInfo(t *testing.T) {
	app := NewBaseApp(BaseAppConfig{DataDir: t.TempDir()})
	posts := NewBaseCollection("posts_lazy")
	users := NewAuthCollection("users_lazy")
	auth := NewRecord(users)
	auth.Set("id", "u1")
	auth.Set("email", "a@example.com")
	ri := &RequestInfo{
		Context: RequestInfoContextDefault,
		Method:  "GET",
		Auth:    auth,
	}

	var r *RecordFieldResolver
	allocs := testing.AllocsPerRun(100, func() {
		r = NewRecordFieldResolver(app, posts, ri, true)
	})
	if allocs > 1 {
		t.Fatalf("expected <=1 alloc for NewRecordFieldResolver, got %v", allocs)
	}
	if r.staticRequestInfo != nil {
		t.Fatal("expected staticRequestInfo to stay nil until requested")
	}

	if res, err := r.Resolve("@request.context"); err != nil || res.Identifier == "" {
		t.Fatalf("expected @request.context to resolve, got res=%#v err=%v", res, err)
	}
	if _, loaded := r.staticRequestInfo["auth"]; loaded {
		t.Fatal("expected auth export to stay lazy for non-auth @request field")
	}

	if _, err := r.resolveStaticRequestField("auth:isset"); err != nil {
		t.Fatalf("unexpected error resolving auth:isset: %v", err)
	}
	if _, loaded := r.staticRequestInfo["auth"]; !loaded {
		t.Fatal("expected auth export to populate when auth path is accessed")
	}
	authMap, ok := r.staticRequestInfo["auth"].(map[string]any)
	if !ok || authMap["id"] != "u1" || authMap["email"] != "a@example.com" {
		t.Fatalf("unexpected lazy auth export: %#v", r.staticRequestInfo["auth"])
	}
}
