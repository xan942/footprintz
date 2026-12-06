package main // same package, so the tests can call newMux()

import (
	"net/http"          // status codes and methods
	"net/http/httptest" // fake requests and a recorder for the answer
	"strings"           // trims the trailing newline from the body
	"testing"           // Go's test runner
)

// TestSignalsAnswer: GET /signals/v1 returns 200, uncacheable JSON; with no CloudFront
// headers every field is null.
func TestSignalsAnswer(t *testing.T) {
	rec := httptest.NewRecorder()                                         // captures what the handler writes
	newMux().ServeHTTP(rec, httptest.NewRequest("GET", signalsPath, nil)) // send one fake request with no CloudFront headers

	if rec.Code != http.StatusOK { // must be 200
		t.Fatalf("status %d, want 200", rec.Code)
	}
	if got := rec.Header().Get("Cache-Control"); got != "no-store" { // must not be cached
		t.Errorf("Cache-Control %q, want no-store", got)
	}
	if got := rec.Header().Get("Content-Type"); got != "application/json" { // must be JSON
		t.Errorf("Content-Type %q, want application/json", got)
	}
	want := `{"ipVersion":null,"network":null,"location":null,"tls":null,"http":null}` // every field present, all null
	if got := strings.TrimSpace(rec.Body.String()); got != want {                      // compare the exact body
		t.Errorf("body %s, want %s", got, want)
	}
}

// TestOtherRequests: other paths get 404, other methods 405.
func TestOtherRequests(t *testing.T) {
	cases := []struct {
		method, path string // the request
		want         int    // expected status
	}{
		{"GET", "/signals/", http.StatusNotFound},          // the bare prefix isn't a route
		{"GET", "/signals/v2", http.StatusNotFound},        // unknown version
		{"POST", signalsPath, http.StatusMethodNotAllowed}, // read-only route
	}
	for _, c := range cases { // run each case
		rec := httptest.NewRecorder()
		newMux().ServeHTTP(rec, httptest.NewRequest(c.method, c.path, nil))
		if rec.Code != c.want {
			t.Errorf("%s %s: status %d, want %d", c.method, c.path, rec.Code, c.want)
		}
	}
}
