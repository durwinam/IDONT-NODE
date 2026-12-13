package rest

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/google/uuid"
)

func TestManagementAPIKeyMiddlewareRejectsMissingAndWrongKeys(t *testing.T) {
	expected := uuid.MustParse("3fa85f64-5717-4562-b3fc-2c963f66afa6")
	called := false
	handler := managementAPIKeyMiddleware(expected)(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		called = true
		w.WriteHeader(http.StatusNoContent)
	}))

	for _, header := range []string{"", "00000000-0000-0000-0000-000000000001", "not-a-uuid"} {
		req := httptest.NewRequest(http.MethodGet, "/health", nil)
		if header != "" {
			req.Header.Set("x-api-key", header)
		}
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("header %q: status = %d, want %d", header, rec.Code, http.StatusUnauthorized)
		}
	}
	if called {
		t.Fatal("protected handler was called for an invalid API key")
	}
}

func TestManagementAPIKeyMiddlewareSetsNoStoreHeaders(t *testing.T) {
	expected := uuid.MustParse("3fa85f64-5717-4562-b3fc-2c963f66afa6")
	handler := managementAPIKeyMiddleware(expected)(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	req := httptest.NewRequest(http.MethodGet, "/health", nil)
	req.Header.Set("x-api-key", expected.String())
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusNoContent)
	}
	if got := rec.Header().Get("Cache-Control"); got != "no-store" {
		t.Fatalf("Cache-Control = %q, want no-store", got)
	}
	if got := rec.Header().Get("X-Content-Type-Options"); got != "nosniff" {
		t.Fatalf("X-Content-Type-Options = %q, want nosniff", got)
	}
}
