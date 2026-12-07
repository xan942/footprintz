package main // same package, so the tests can call newMux and listen directly

import (
	"context"           // the client's dialer
	"encoding/json"     // reads answers
	"fmt"               // builds tokens
	"net"               // dials the socket
	"net/http"          // client and status codes
	"net/http/httptest" // fake requests and a recorder for the answer
	"os"                // checks the socket's permissions
	"path/filepath"     // a socket path in the test's temp directory
	"testing"           // Go's test runner
	"time"              // a fixed clock
)

// TestLookupRoute: status codes and bodies for good, bad and full cases.
func TestLookupRoute(t *testing.T) {
	t0 := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)          // a fixed clock
	mux := newMux(newStore(nil), func() time.Time { return t0 }) // fresh store

	cases := []struct {
		method, target string // request
		code           int    // expected status
	}{
		{"GET", "/lookup?t=" + tokA, http.StatusOK},                                       // valid token
		{"GET", "/lookup?t=" + tokA[:31], http.StatusBadRequest},                          // too short
		{"GET", "/lookup?t=" + "0123456789ABCDEF0123456789ABCDEF", http.StatusBadRequest}, // upper case refused
		{"GET", "/lookup", http.StatusBadRequest},                                         // missing
		{"POST", "/lookup?t=" + tokA, http.StatusMethodNotAllowed},                        // wrong method
		{"GET", "/other", http.StatusNotFound},                                            // wrong path
	}
	for _, c := range cases { // each case
		rec := httptest.NewRecorder()                                    // captures the answer
		mux.ServeHTTP(rec, httptest.NewRequest(c.method, c.target, nil)) // run the route
		if rec.Code != c.code {                                          // compare
			t.Errorf("%s %s: %d, want %d", c.method, c.target, rec.Code, c.code) // mismatch
		}
	}

	rec := httptest.NewRecorder()                                                           // a fresh answer
	mux.ServeHTTP(rec, httptest.NewRequest("GET", "/lookup?t="+tokA, nil))                  // valid token again
	var st status                                                                           // parsed body
	if err := json.Unmarshal(rec.Body.Bytes(), &st); err != nil || st.Status != "waiting" { // JSON, still waiting
		t.Errorf("body %q: %v", rec.Body.String(), err) // wrong
	}
	if rec.Header().Get("Cache-Control") != "no-store" { // never cached
		t.Error("missing Cache-Control: no-store") // wrong
	}
}

// TestLookupBusy: a new token gets 503 when the store is full.
func TestLookupBusy(t *testing.T) {
	t0 := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC) // a fixed clock
	s := newStore(nil)                                  // empty store
	for i := 0; i < maxTokens; i++ {                    // fill it
		s.ask(fmt.Sprintf("%032x", i), t0) // distinct valid tokens
	}
	rec := httptest.NewRecorder()                                                                                // captures the answer
	newMux(s, func() time.Time { return t0 }).ServeHTTP(rec, httptest.NewRequest("GET", "/lookup?t="+tokA, nil)) // a new token
	if rec.Code != http.StatusServiceUnavailable {                                                               // full
		t.Errorf("code %d, want 503", rec.Code) // wrong
	}
}

// TestSocket: the socket is created with mode 0660, replaces a stale file, and serves.
func TestSocket(t *testing.T) {
	path := filepath.Join(t.TempDir(), "dnslog.sock")      // a private temp directory
	if err := os.WriteFile(path, nil, 0o600); err != nil { // a stale file in the way
		t.Fatal(err) // stop
	}
	ln, err := listen(path) // create the socket
	if err != nil {         // should replace the stale file
		t.Fatal(err) // stop
	}
	info, err := os.Stat(path) // the socket's details
	if err != nil {            // vanished
		t.Fatal(err) // stop
	}
	if info.Mode().Perm() != socketMode || info.Mode()&os.ModeSocket == 0 { // a socket, mode 0660
		t.Fatalf("mode %v", info.Mode()) // wrong
	}

	srv := &http.Server{Handler: newMux(newStore(nil), time.Now)} // serve the real route
	go srv.Serve(ln)                                              // in the background
	defer srv.Close()                                             // stop at the end

	client := &http.Client{Transport: &http.Transport{ // a client that dials the socket
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) { // ignore host and port
			return (&net.Dialer{}).DialContext(ctx, "unix", path) // always the socket
		},
	}}
	resp, err := client.Get("http://dnslog" + lookupPath + "?t=" + tokA) // the host name is ignored
	if err != nil {                                                      // couldn't connect
		t.Fatal(err) // stop
	}
	resp.Body.Close()                     // not needed
	if resp.StatusCode != http.StatusOK { // served
		t.Errorf("status %d", resp.StatusCode) // wrong
	}
}
