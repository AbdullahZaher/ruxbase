package security_test

import (
	"errors"
	"testing"
	"time"

	"github.com/AbdullahZaher/ruxbase/tools/security"
	"github.com/golang-jwt/jwt/v5"
)

func TestParseUnverifiedJWT(t *testing.T) {
	// invalid formatted JWT
	result1, err1 := security.ParseUnverifiedJWT("eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9.eyJuYW1lIjoidGVzdCJ9")
	if err1 == nil {
		t.Error("Expected error got nil")
	}
	if len(result1) > 0 {
		t.Error("Expected no parsed claims, got", result1)
	}

	// properly formatted JWT with INVALID claims
	// {"name": "test", "exp":1516239022}
	result2, err2 := security.ParseUnverifiedJWT("eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9.eyJuYW1lIjoidGVzdCIsImV4cCI6MTUxNjIzOTAyMn0.xYHirwESfSEW3Cq2BL47CEASvD_p_ps3QCA54XtNktU")
	if err2 == nil {
		t.Error("Expected error got nil")
	}
	if len(result2) != 2 || result2["name"] != "test" {
		t.Errorf("Expected to have 2 claims, got %v", result2)
	}

	// properly formatted JWT with VALID claims (missing exp)
	// {"name": "test"}
	result3, err3 := security.ParseUnverifiedJWT("eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9.eyJuYW1lIjoidGVzdCJ9.ml0QsTms3K9wMygTu41ZhKlTyjmW9zHQtoS8FUsCCjU")
	if err3 != nil {
		t.Error("Expected nil, got", err3)
	}
	if len(result3) != 1 || result3["name"] != "test" {
		t.Errorf("Expected to have 1 claim, got %v", result3)
	}

	// properly formatted JWT with VALID claims (valid exp)
	// {"name": "test", "exp": 2524604461}
	result4, err4 := security.ParseUnverifiedJWT("eyJ0eXAiOiJKV1QiLCJhbGciOiJIUzI1NiJ9.eyJuYW1lIjoidGVzdCIsImV4cCI6MjUyNDYwNDQ2MX0.VIEO73GP5QRQOSfHgQhaqeuYqcx59vL3xlxmFP-fytQ")
	if err4 != nil {
		t.Error("Expected nil, got", err4)
	}
	if len(result4) != 2 || result4["name"] != "test" {
		t.Errorf("Expected to have 2 claims, got %v", result4)
	}
}

func TestParseJWT(t *testing.T) {
	scenarios := []struct {
		name         string
		token        string
		secret       string
		expectError  bool
		expectClaims jwt.MapClaims
	}{
		{
			"invalid formatted JWT",
			"eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9.eyJuYW1lIjoidGVzdCJ9",
			"test",
			true,
			nil,
		},
		{
			"properly formatted JWT with INVALID claims and INVALID secret",
			// {"name": "test", "exp": 1516239022}
			"eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9.eyJuYW1lIjoidGVzdCIsImV4cCI6MTUxNjIzOTAyMn0.xYHirwESfSEW3Cq2BL47CEASvD_p_ps3QCA54XtNktU",
			"invalid",
			true,
			nil,
		},
		{
			"properly formatted JWT with INVALID claims and VALID secret",
			// {"name": "test", "exp": 1516239022}
			"eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9.eyJuYW1lIjoidGVzdCIsImV4cCI6MTUxNjIzOTAyMn0.xYHirwESfSEW3Cq2BL47CEASvD_p_ps3QCA54XtNktU",
			"test",
			true,
			nil,
		},
		{
			"properly formatted JWT with VALID claims and INVALID secret",
			// {"name": "test", "exp": 2524604461}
			"eyJ0eXAiOiJKV1QiLCJhbGciOiJIUzI1NiJ9.eyJuYW1lIjoidGVzdCIsImV4cCI6MjUyNDYwNDQ2MX0.VIEO73GP5QRQOSfHgQhaqeuYqcx59vL3xlxmFP-fytQ",
			"invalid",
			true,
			nil,
		},
		{
			"properly formatted JWT with VALID claims and VALID secret",
			// {"name": "test", "exp": 2524604461}
			"eyJ0eXAiOiJKV1QiLCJhbGciOiJIUzI1NiJ9.eyJuYW1lIjoidGVzdCIsImV4cCI6MjUyNDYwNDQ2MX0.VIEO73GP5QRQOSfHgQhaqeuYqcx59vL3xlxmFP-fytQ",
			"test",
			false,
			jwt.MapClaims{"name": "test", "exp": 2524604461.0},
		},
		{
			"properly formatted JWT with VALID claims (without exp) and VALID secret",
			// {"name": "test"}
			"eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9.eyJuYW1lIjoidGVzdCJ9.ml0QsTms3K9wMygTu41ZhKlTyjmW9zHQtoS8FUsCCjU",
			"test",
			false,
			jwt.MapClaims{"name": "test"},
		},
	}

	for _, s := range scenarios {
		t.Run(s.name, func(t *testing.T) {
			result, err := security.ParseJWT(s.token, s.secret)

			hasErr := err != nil

			if hasErr != s.expectError {
				t.Fatalf("Expected hasErr %v, got %v (%v)", s.expectError, hasErr, err)
			}

			if len(result) != len(s.expectClaims) {
				t.Fatalf("Expected %v claims got %v", s.expectClaims, result)
			}

			for k, v := range s.expectClaims {
				v2, ok := result[k]
				if !ok {
					t.Fatalf("Missing expected claim %q", k)
				}
				if v != v2 {
					t.Fatalf("Expected %v for %q claim, got %v", v, k, v2)
				}
			}
		})
	}
}

func TestNewJWT(t *testing.T) {
	scenarios := []struct {
		name        string
		claims      jwt.MapClaims
		key         string
		duration    time.Duration
		expectError bool
	}{
		{"empty, zero duration", jwt.MapClaims{}, "", 0, true},
		{"empty, 10 seconds duration", jwt.MapClaims{}, "", 10 * time.Second, false},
		{"non-empty, 10 seconds duration", jwt.MapClaims{"name": "test"}, "test", 10 * time.Second, false},
	}

	for _, s := range scenarios {
		t.Run(s.name, func(t *testing.T) {
			token, tokenErr := security.NewJWT(s.claims, s.key, s.duration)
			if tokenErr != nil {
				t.Fatalf("Expected NewJWT to succeed, got error %v", tokenErr)
			}

			claims, parseErr := security.ParseJWT(token, s.key)

			hasParseErr := parseErr != nil
			if hasParseErr != s.expectError {
				t.Fatalf("Expected hasParseErr to be %v, got %v (%v)", s.expectError, hasParseErr, parseErr)
			}

			if s.expectError {
				return
			}

			if _, ok := claims["exp"]; !ok {
				t.Fatalf("Missing required claim exp, got %v", claims)
			}

			// clear exp claim to match with the scenario ones
			delete(claims, "exp")

			if len(claims) != len(s.claims) {
				t.Fatalf("Expected %v claims, got %v", s.claims, claims)
			}

			for k, v := range claims {
				if v != s.claims[k] {
					t.Fatalf("Expected %v for %q claim, got %v", s.claims[k], k, v)
				}
			}
		})
	}
}

func TestParseJWTWithKeyFunc(t *testing.T) {
	validToken, err := security.NewJWT(jwt.MapClaims{"id": "u1"}, "secret", time.Minute)
	if err != nil {
		t.Fatal(err)
	}

	// Valid token invokes keyFunc once and returns verified claims.
	calls := 0
	claims, err := security.ParseJWTWithKeyFunc(validToken, func(c jwt.MapClaims) (string, error) {
		calls++
		if c["id"] != "u1" {
			t.Fatalf("unexpected id claim %v", c["id"])
		}
		return "secret", nil
	})
	if err != nil || calls != 1 || claims["id"] != "u1" {
		t.Fatalf("expected success with 1 keyFunc call, got err=%v calls=%d claims=%v", err, calls, claims)
	}

	// Bad signature rejects.
	if _, err := security.ParseJWTWithKeyFunc(validToken, func(jwt.MapClaims) (string, error) {
		return "wrong", nil
	}); err == nil {
		t.Fatal("expected error for wrong signing key")
	}

	// Claims are checked before keyFunc, as the original FindAuthRecordByToken
	// did with ParseUnverifiedJWT: a correctly signed but expired token never
	// reaches the record lookup.
	expiredValid, err := security.NewJWT(jwt.MapClaims{"id": "u1"}, "secret", -time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	calls = 0
	if _, err := security.ParseJWTWithKeyFunc(expiredValid, func(jwt.MapClaims) (string, error) {
		calls++
		return "secret", nil
	}); !errors.Is(err, jwt.ErrTokenExpired) || calls != 0 {
		t.Fatalf("expected expiry error with 0 keyFunc calls, got err=%v calls=%d", err, calls)
	}

	// An expired token is rejected on its claims even when the key is wrong.
	if _, err := security.ParseJWTWithKeyFunc(expiredValid, func(jwt.MapClaims) (string, error) {
		return "wrong", nil
	}); !errors.Is(err, jwt.ErrTokenExpired) {
		t.Fatalf("expected expiry error for expired token with wrong key, got %v", err)
	}

	// alg:none is rejected by its signing method after keyFunc, because the
	// original FindAuthRecordByToken read the record before checking the method.
	noneToken := "eyJhbGciOiJub25lIiwidHlwIjoiSldUIn0.eyJpZCI6InUxIn0."
	calls = 0
	if _, err := security.ParseJWTWithKeyFunc(noneToken, func(jwt.MapClaims) (string, error) {
		calls++
		return "", nil
	}); err == nil || calls != 1 {
		t.Fatalf("expected alg:none error after 1 keyFunc call, got err=%v calls=%d", err, calls)
	}

	// A future iat is rejected before keyFunc, as ParseUnverifiedJWT rejects it.
	futureIAT, err := security.NewJWT(jwt.MapClaims{"id": "u1", "iat": time.Now().Add(time.Hour).Unix()}, "secret", 2*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	calls = 0
	if _, err := security.ParseJWTWithKeyFunc(futureIAT, func(jwt.MapClaims) (string, error) {
		calls++
		return "secret", nil
	}); !errors.Is(err, jwt.ErrTokenUsedBeforeIssued) || calls != 0 {
		t.Fatalf("expected future iat rejected with 0 keyFunc calls, got err=%v calls=%d", err, calls)
	}
}

// TestParseJWTWithKeyFuncMatchesUnverifiedClaimChecks pins the claim rejections
// of ParseJWTWithKeyFunc to ParseUnverifiedJWT, the claim checks the original
// FindAuthRecordByToken ran before any record lookup.
func TestParseJWTWithKeyFuncMatchesUnverifiedClaimChecks(t *testing.T) {
	now := time.Now()
	cases := []struct {
		name     string
		payload  jwt.MapClaims
		duration time.Duration
	}{
		{"valid", jwt.MapClaims{"id": "u1"}, time.Minute},
		{"expired", jwt.MapClaims{"id": "u1"}, -time.Minute},
		{"future iat", jwt.MapClaims{"id": "u1", "iat": now.Add(time.Hour).Unix()}, 2 * time.Hour},
		{"malformed iat", jwt.MapClaims{"id": "u1", "iat": "soon"}, time.Hour},
		{"future nbf", jwt.MapClaims{"id": "u1", "nbf": now.Add(time.Hour).Unix()}, 2 * time.Hour},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			token, err := security.NewJWT(tc.payload, "secret", tc.duration)
			if err != nil {
				t.Fatal(err)
			}

			_, wantErr := security.ParseUnverifiedJWT(token)

			calls := 0
			_, gotErr := security.ParseJWTWithKeyFunc(token, func(jwt.MapClaims) (string, error) {
				calls++
				return "secret", nil
			})

			if (wantErr == nil) != (gotErr == nil) {
				t.Fatalf("accept/reject mismatch: ParseUnverifiedJWT err=%v, ParseJWTWithKeyFunc err=%v", wantErr, gotErr)
			}
			if wantErr != nil {
				if gotErr.Error() != wantErr.Error() {
					t.Fatalf("error mismatch: want %q, got %q", wantErr, gotErr)
				}
				if calls != 0 {
					t.Fatalf("claim-rejected token reached keyFunc %d times", calls)
				}
				return
			}
			if calls != 1 {
				t.Fatalf("accepted token: expected 1 keyFunc call, got %d", calls)
			}
		})
	}
}
