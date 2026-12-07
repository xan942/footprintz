package main // same package, so the tests can use dnsHandler directly

import (
	"bytes"             // captures log output
	"encoding/json"     // reads answers
	"log"               // redirected to check nothing sensitive is logged
	"net"               // the fake helper's socket
	"net/http"          // the fake helper's handler and status codes
	"net/http/httptest" // fake requests and a recorder for the answer
	"path/filepath"     // a socket path in the test's temp directory
	"strings"           // checks log text
	"testing"           // Go's test runner
)

const tokA = "0123456789abcdef0123456789abcdef" // a valid token (named like the helper's tests)

// fakeHelper serves the helper's /lookup route on a Unix socket with a fixed body and
// status, and returns a handler pointed at it.
func fakeHelper(t *testing.T, code int, body string) *dnsHandler {
	sock := filepath.Join(t.TempDir(), "dnslog.sock") // private temp directory
	ln, err := net.Listen("unix", sock)               // the socket
	if err != nil {                                   // couldn't create it
		t.Fatal(err) // stop
	}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { // every request
		if r.URL.Path != "/lookup" || r.URL.Query().Get("t") != tokA { // the token is passed on unchanged
			t.Errorf("helper got %s", r.URL) // wrong request
		}
		w.WriteHeader(code)   // the chosen status
		w.Write([]byte(body)) // the chosen body
	})}
	go srv.Serve(ln)                  // in the background
	t.Cleanup(func() { srv.Close() }) // stop after the test
	return newDNSHandler(sock)        // the real handler, pointed at the fake
}

// get runs one request through h with the visitor's ASN header set, and returns the
// status and parsed body.
func get(t *testing.T, h http.Handler, token, viewerASN string) (int, dnsAnswer) {
	req := httptest.NewRequest("GET", dnsPath+"?t="+token, nil) // the page's poll
	if viewerASN != "" {                                        // CloudFront's ASN header
		req.Header.Set(hdrASN, viewerASN) // set it
	}
	rec := httptest.NewRecorder()                                // captures the answer
	h.ServeHTTP(rec, req)                                        // run it
	var a dnsAnswer                                              // parsed body
	if err := json.Unmarshal(rec.Body.Bytes(), &a); err != nil { // must be JSON
		t.Fatalf("body %q: %v", rec.Body.String(), err) // stop
	}
	if rec.Header().Get("Cache-Control") != "no-store" { // never cached
		t.Error("missing Cache-Control: no-store") // wrong
	}
	return rec.Code, a // status and body
}

// TestDNSFound: the helper's ASNs come back named and classified, in order.
func TestDNSFound(t *testing.T) {
	h := fakeHelper(t, 200, `{"status":"found","resolvers":5,"subnet":true,"asns":[21928,13335,64500,0]}`) // four networks
	code, a := get(t, h, tokA, "21928")                                                                    // visitor on T-Mobile
	if code != 200 || a.Status != "found" || !a.Subnet || len(a.Resolvers) != 4 {                          // shape
		t.Fatalf("got %d %+v", code, a) // wrong
	}
	kinds := []string{a.Resolvers[0].Kind, a.Resolvers[1].Kind, a.Resolvers[2].Kind, a.Resolvers[3].Kind} // in order
	if strings.Join(kinds, ",") != "provider,public,other,unknown" {                                      // each kind once
		t.Errorf("kinds %v", kinds) // wrong
	}
	if a.Resolvers[1].Name == nil || *a.Resolvers[1].Name != "Cloudflare" { // table name
		t.Errorf("name %v", a.Resolvers[1].Name) // wrong
	}
}

// TestDNSWaiting: waiting and none give an empty list, not null.
func TestDNSWaiting(t *testing.T) {
	for _, st := range []string{"waiting", "none"} { // both states without resolvers
		h := fakeHelper(t, 200, `{"status":"`+st+`","resolvers":0,"subnet":false}`)       // helper's answer
		code, a := get(t, h, tokA, "")                                                    // no ASN header
		if code != 200 || a.Status != st || a.Resolvers == nil || len(a.Resolvers) != 0 { // empty list
			t.Errorf("%s: got %d %+v", st, code, a) // wrong
		}
	}
}

// TestDNSBadToken: a malformed token is refused before the helper is asked.
func TestDNSBadToken(t *testing.T) {
	h := newDNSHandler(filepath.Join(t.TempDir(), "none.sock"))                               // no helper behind it
	for _, tok := range []string{"", "abc", strings.ToUpper(tokA), tokA + "0", "../lookup"} { // bad tokens
		if code, a := get(t, h, tok, ""); code != 400 || a.Status != "bad token" { // refused
			t.Errorf("%q: got %d %+v", tok, code, a) // wrong
		}
	}
}

// TestDNSUnavailable: no helper, a busy helper or a strange answer give 503, and the
// log line never contains the token.
func TestDNSUnavailable(t *testing.T) {
	var buf bytes.Buffer     // captured log
	old := log.Writer()      // where logs normally go
	log.SetOutput(&buf)      // redirect
	defer log.SetOutput(old) // restore at the end
	cases := map[string]*dnsHandler{
		"no helper": newDNSHandler(filepath.Join(t.TempDir(), "none.sock")), // nothing listening
		"busy":      fakeHelper(t, 503, `{"error":"busy"}`),                 // store full
		"nonsense":  fakeHelper(t, 200, `{"status":"maybe"}`),               // unknown status
		"not json":  fakeHelper(t, 200, `<html>`),                           // not JSON at all
	}
	for label, h := range cases { // each failure
		if code, a := get(t, h, tokA, ""); code != 503 || a.Status != "unavailable" { // reported as unavailable
			t.Errorf("%s: got %d %+v", label, code, a) // wrong
		}
	}
	if strings.Contains(buf.String(), tokA) { // the token must never reach the journal
		t.Errorf("log contains the token: %s", buf.String()) // it did
	}
	if !strings.Contains(buf.String(), "dns: helper unavailable") { // but failures are logged
		t.Errorf("no failure logged: %q", buf.String()) // nothing
	}
}
