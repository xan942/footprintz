package main // same package, so the tests can call newMux()

import (
	"encoding/json"     // reads the JSON answer
	"net/http"          // status codes and methods
	"net/http/httptest" // fake requests and a recorder for the answer
	"testing"           // Go's test runner
)

// TestSignalsAnswer: GET /signals/v1 returns 200, uncacheable JSON with status "ok".
func TestSignalsAnswer(t *testing.T) {
	rec := httptest.NewRecorder()                                         // captures what the handler writes
	newMux().ServeHTTP(rec, httptest.NewRequest("GET", signalsPath, nil)) // send one fake request

	if rec.Code != http.StatusOK { // must be 200
		t.Fatalf("status %d, want 200", rec.Code)
	}
	if got := rec.Header().Get("Cache-Control"); got != "no-store" { // must not be cached
		t.Errorf("Cache-Control %q, want no-store", got)
	}
	if got := rec.Header().Get("Content-Type"); got != "application/json" { // must be JSON
		t.Errorf("Content-Type %q, want application/json", got)
	}
	var body answer                                                 // decoded answer
	if err := json.NewDecoder(rec.Body).Decode(&body); err != nil { // must be valid JSON
		t.Fatalf("body is not JSON: %v", err)
	}
	if body.Status != "ok" { // and say ok
		t.Errorf("status field %q, want ok", body.Status)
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
