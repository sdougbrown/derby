package auth

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestBearerCheckRejectsMissingMalformedAndInvalidTokens(t *testing.T) {
	t.Parallel()

	validator, err := NewBearer("fake-stage2-token")
	if err != nil {
		t.Fatalf("NewBearer returned error: %v", err)
	}
	for name, header := range map[string]string{
		"missing":        "",
		"missing-token":  "Bearer ",
		"missing-scheme": "fake-stage2-token",
		"wrong-scheme":   "Basic fake-stage2-token",
		"extra-spaces":   "Bearer fake stage2 token",
		"wrong-token":    "Bearer wrong-token",
	} {
		t.Run(name, func(t *testing.T) {
			err := validator.Check(header)
			if err == nil {
				t.Fatal("expected an auth error")
			}
		})
	}
	if err := validator.Check("Bearer fake-stage2-token"); err != nil {
		t.Fatalf("valid bearer rejected: %v", err)
	}
}

func TestBearerRejectsMalformedConfiguredTokensAndEnforcesMinimumBits(t *testing.T) {
	t.Parallel()

	for _, token := range []string{" leading", "trailing ", "contains space", "contains\ttab"} {
		if _, err := NewBearer(token); err == nil {
			t.Fatalf("NewBearer accepted malformed token %q", token)
		}
	}
	if _, err := NewBearerWithMinimumBits("too-short", 256); err == nil {
		t.Fatal("expected weak token to be rejected")
	}
	const token256 = "AAECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh8"
	if _, err := NewBearerWithMinimumBits(token256, 256); err != nil {
		t.Fatalf("strong test token rejected: %v", err)
	}
	if _, err := NewBearerWithMinimumBits(token256, 257); err == nil {
		t.Fatal("expected decoded 256-bit token to fail a 257-bit minimum")
	}
	if _, err := NewBearerWithMinimumBits("AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA====", 256); err == nil {
		t.Fatal("expected padded token to be rejected")
	}
}

func TestBearerFromSHA256MatchesWithoutPlaintextInitialization(t *testing.T) {
	t.Parallel()

	validator, err := NewBearerFromSHA256("7c7b2659d108c77583a0ccdeb668aea8ecb97003afd314fe498fe15106c3b2e0")
	if err != nil {
		t.Fatalf("NewBearerFromSHA256 returned error: %v", err)
	}
	if err := validator.Check("Bearer fake-stage2-token"); err != nil {
		t.Fatalf("valid bearer rejected: %v", err)
	}
	if err := validator.Check("Bearer wrong-token"); !errors.Is(err, ErrInvalidBearerToken) {
		t.Fatalf("wrong token err = %v", err)
	}
	for _, digest := range []string{"", "7C7B2659D108C77583A0CCDEB668AEA8ECB97003AFD314FE498FE15106C3B2E0", "zz7b2659d108c77583a0ccdeb668aea8ecb97003afd314fe498fe15106c3b2e0"} {
		if _, err := NewBearerFromSHA256(digest); err == nil {
			t.Fatalf("accepted invalid digest %q", digest)
		}
	}
}

func TestBearerMiddlewareReturnsReasonToUnauthorizedHandler(t *testing.T) {
	t.Parallel()

	validator, err := NewBearer("fake-stage2-token")
	if err != nil {
		t.Fatalf("NewBearer returned error: %v", err)
	}
	var got error
	middleware := validator.Middleware(func(w http.ResponseWriter, r *http.Request, err error) {
		got = err
		w.WriteHeader(http.StatusUnauthorized)
	})
	handler := middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))

	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/api/v1/test", nil))
	if recorder.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d", recorder.Code)
	}
	if !errors.Is(got, ErrMissingAuthorization) {
		t.Fatalf("reason = %v", got)
	}
}

func TestBearerCheckMatchesAcrossDifferentTokenLengths(t *testing.T) {
	t.Parallel()

	validator, err := NewBearer("fake-stage2-token")
	if err != nil {
		t.Fatalf("NewBearer returned error: %v", err)
	}
	if err := validator.Check("Bearer x"); !errors.Is(err, ErrInvalidBearerToken) {
		t.Fatalf("short token err = %v", err)
	}
	if err := validator.Check("Bearer this-token-is-much-longer-than-the-expected-one"); !errors.Is(err, ErrInvalidBearerToken) {
		t.Fatalf("long token err = %v", err)
	}
}
