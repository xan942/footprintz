package main // same package, so the tests can call the parser, store and poller directly

import (
	"context"           // runs and stops the poller
	"encoding/json"     // reads the fake server's requests, writes its answers
	"fmt"               // builds tokens and lines
	"net/http"          // the fake Logs API's handler
	"net/http/httptest" // runs the fake Logs API on loopback
	"net/netip"         // expected addresses
	"strings"           // checks headers and error text
	"sync/atomic"       // counts calls across goroutines
	"testing"           // Go's test runner
	"time"              // fixed clocks and waits
)

const (
	tokA = "0123456789abcdef0123456789abcdef" // a valid token
	tokB = "fedcba9876543210fedcba9876543210" // another
)

// line builds a query log line in Route 53's format, using documentation addresses.
func line(name, resolver, subnet string) string {
	return "1.0 2026-12-07T09:43:34Z Z059945933T047ZJB1U17 " + name + " A NXDOMAIN UDP LAX53-R4 " + resolver + " " + subnet
}

// TestParseLine: token lookups are read; everything else is skipped.
func TestParseLine(t *testing.T) {
	cases := []struct {
		name, in string     // label, log line
		ok       bool       // expected to be a token lookup
		resolver netip.Addr // expected resolver
		subnet   bool       // expected subnet flag
	}{
		{"ipv4", line(tokA+".dns.footprintz.fyi", "192.0.2.53", "-"), true, netip.MustParseAddr("192.0.2.53"), false},                         // plain lookup
		{"ipv6+subnet", line(tokA+".dns.footprintz.fyi", "2001:db8::53", "198.51.100.0/24"), true, netip.MustParseAddr("2001:db8::53"), true}, // client subnet sent
		{"mixed case", line(strings.ToUpper(tokA)+".DNS.footprintz.FYI", "192.0.2.53", "-"), true, netip.MustParseAddr("192.0.2.53"), false},  // case randomised by the resolver
		{"trailing dot", line(tokA+".dns.footprintz.fyi.", "192.0.2.53", "-"), true, netip.MustParseAddr("192.0.2.53"), false},                // fully qualified name
		{"zone apex", line("dns.footprintz.fyi", "192.0.2.53", "-"), false, netip.Addr{}, false},                                              // DNSKEY/NS queries carry no token
		{"short token", line(tokA[:31]+".dns.footprintz.fyi", "192.0.2.53", "-"), false, netip.Addr{}, false},                                 // 31 characters
		{"not hex", line(strings.Repeat("g", 32)+".dns.footprintz.fyi", "192.0.2.53", "-"), false, netip.Addr{}, false},                       // non-hex letters
		{"extra label", line("x."+tokA+".dns.footprintz.fyi", "192.0.2.53", "-"), false, netip.Addr{}, false},                                 // more than one label
		{"other zone", line(tokA+".example.com", "192.0.2.53", "-"), false, netip.Addr{}, false},                                              // not this zone
		{"bad address", line(tokA+".dns.footprintz.fyi", "not-an-ip", "-"), false, netip.Addr{}, false},                                       // unreadable resolver
		{"test event", "Route 53 created a test log event", false, netip.Addr{}, false},                                                       // Route 53's first line
	}
	for _, c := range cases { // each case
		token, resolver, subnet, ok := parseLine(c.in)                                             // parse it
		if ok != c.ok || (ok && (token != tokA || resolver != c.resolver || subnet != c.subnet)) { // compare
			t.Errorf("%s: got %q %v %v %v", c.name, token, resolver, subnet, ok) // mismatch
		}
	}
}

// TestStoreFlow: waiting, then found with the count and flag, then forgotten.
func TestStoreFlow(t *testing.T) {
	s := newStore(nil)                                  // empty store
	t0 := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC) // a fixed clock

	if st, _ := s.ask(tokA, t0); st.Status != "waiting" { // nothing seen yet
		t.Fatalf("first ask: %+v", st) // wrong
	}
	s.record([]string{ // one read's lines
		line(tokA+".dns.footprintz.fyi", "192.0.2.53", "-"),                 // resolver 1
		line(tokA+".dns.footprintz.fyi", "192.0.2.53", "-"),                 // resolver 1 again (retry)
		line(tokA+".dns.footprintz.fyi", "2001:db8::53", "198.51.100.0/24"), // resolver 2, with a subnet
		line(tokB+".dns.footprintz.fyi", "192.0.2.99", "-"),                 // a token nobody asked about
	})
	st, _ := s.ask(tokA, t0.Add(40*time.Second))                                   // asked again 40 s later
	if st.Status != "found" || st.Resolvers != 2 || !st.Subnet || st.ASNs != nil { // two distinct resolvers, subnet seen, no table
		t.Errorf("after record: %+v", st) // wrong
	}
	if _, tracked := s.tokens[tokB]; tracked { // unasked tokens are never stored
		t.Error("unasked token was stored") // it was
	}

	s.expire(t0.Add(tokenTTL + time.Second)) // past the token lifetime
	if len(s.tokens) != 0 {                  // all gone
		t.Errorf("%d tokens left after expiry", len(s.tokens)) // some remain
	}
}

// TestStoreNone: no lookup within noneAfter gives "none".
func TestStoreNone(t *testing.T) {
	s := newStore(nil)                                                            // empty store
	t0 := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)                           // a fixed clock
	s.ask(tokA, t0)                                                               // first ask
	if st, _ := s.ask(tokA, t0.Add(noneAfter+time.Second)); st.Status != "none" { // past the limit
		t.Errorf("got %+v", st) // wrong
	}
}

// TestStoreFull: a new token is refused once maxTokens are tracked; known ones still answer.
func TestStoreFull(t *testing.T) {
	s := newStore(nil)                                  // empty store
	t0 := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC) // a fixed clock
	for i := 0; i < maxTokens; i++ {                    // fill it
		s.ask(fmt.Sprintf("%032x", i), t0) // distinct valid tokens
	}
	if _, ok := s.ask(tokA, t0); ok { // one more new token
		t.Error("new token accepted when full") // shouldn't be
	}
	if _, ok := s.ask(fmt.Sprintf("%032x", 0), t0); !ok { // an existing token
		t.Error("known token refused when full") // should still answer
	}
}

// TestStoreASNs: resolvers are grouped by network, largest group first, capped at maxASNs.
func TestStoreASNs(t *testing.T) {
	nets := map[string]uint32{ // address → ASN for this test
		"192.0.2.1": 64500, "192.0.2.2": 64500, "192.0.2.3": 64500, // three in 64500
		"198.51.100.1": 64502, "198.51.100.2": 64502, // two in 64502
		"203.0.113.1": 64501, "203.0.113.2": 64503, "203.0.113.3": 64504, // one each
	}
	s := newStore(func(a netip.Addr) uint32 { return nets[a.String()] }) // unknown addresses give 0
	t0 := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)                  // a fixed clock
	s.ask(tokA, t0)                                                      // start tracking
	var lines []string                                                   // one line per address
	for a := range nets {                                                // each known address
		lines = append(lines, line(tokA+".dns.footprintz.fyi", a, "-")) // a lookup from it
	}
	lines = append(lines, line(tokA+".dns.footprintz.fyi", "10.9.9.9", "-")) // an address not in the table
	s.record(lines)                                                          // record them all
	st, _ := s.ask(tokA, t0)                                                 // the answer
	want := []uint32{64500, 64502, 0, 64501}                                 // 3, 2, then ties of 1 by number (0 = unknown)
	if fmt.Sprint(st.ASNs) != fmt.Sprint(want) || st.Resolvers != 9 {        // compare
		t.Errorf("ASNs %v (resolvers %d), want %v (9)", st.ASNs, st.Resolvers, want) // wrong
	}
}

// stubCreds always returns fixed keys.
type stubCreds struct{}

func (stubCreds) get(context.Context, time.Time) (credentials, error) { // the credGetter method
	return credentials{accessKeyID: "AKID", secretKey: "SECRET", sessionToken: "SESSION"}, nil // fixed keys
}

// fakeLogs serves FilterLogEvents with two pages of lines, checking each request.
func fakeLogs(t *testing.T, calls *atomic.Int32) *httptest.Server {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { // every request
		calls.Add(1)                                                         // count it
		if r.Header.Get("X-Amz-Target") != "Logs_20140328.FilterLogEvents" { // the action
			t.Errorf("target %q", r.Header.Get("X-Amz-Target")) // wrong
		}
		if !strings.HasPrefix(r.Header.Get("Authorization"), "AWS4-HMAC-SHA256 Credential=AKID/") { // signed with the keys
			t.Errorf("authorization %q", r.Header.Get("Authorization")) // not signed
		}
		var req filterRequest                                                                        // the body
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.LogGroupName != logGroup { // the right log group
			t.Errorf("body %+v %v", req, err) // wrong
		}
		var out filterResponse   // the answer
		if req.NextToken == "" { // first page
			out.Events = append(out.Events, struct {
				Message string `json:"message"`
			}{line(tokA+".dns.footprintz.fyi", "192.0.2.53", "-")}) // one line
			out.NextToken = "page2" // more to come
		} else { // second page
			out.Events = append(out.Events, struct {
				Message string `json:"message"`
			}{line(tokA+".dns.footprintz.fyi", "2001:db8::53", "-")}) // another line
		}
		json.NewEncoder(w).Encode(out) // send it
	}))
	t.Cleanup(srv.Close) // stop it after the test
	return srv           // its URL is srv.URL
}

// TestPollOnce: one read follows both pages and records both lines.
func TestPollOnce(t *testing.T) {
	var calls atomic.Int32                                                                                                    // call counter
	srv := fakeLogs(t, &calls)                                                                                                // the fake API
	s := newStore(nil)                                                                                                        // empty store
	now := time.Now()                                                                                                         // real clock
	p := &poller{store: s, creds: stubCreds{}, endpoint: srv.URL, client: srv.Client(), now: func() time.Time { return now }} // pointed at the fake
	s.ask(tokA, now)                                                                                                          // someone is asking
	if err := p.pollOnce(context.Background()); err != nil {                                                                  // one read
		t.Fatal(err) // stop
	}
	if calls.Load() != 2 { // two pages
		t.Errorf("calls = %d, want 2", calls.Load()) // wrong
	}
	if st, _ := s.ask(tokA, now); st.Resolvers != 2 { // a line from each page
		t.Errorf("got %+v", st) // wrong
	}
}

// TestPollError: an AWS error gives its type only, never its message.
func TestPollError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { // always fails
		w.WriteHeader(http.StatusBadRequest)                                                            // 400
		w.Write([]byte(`{"__type":"AccessDeniedException","message":"details that stay out of logs"}`)) // AWS's error shape
	}))
	defer srv.Close()                                                                                                      // stop it after the test
	p := &poller{store: newStore(nil), creds: stubCreds{}, endpoint: srv.URL, client: srv.Client(), now: time.Now}         // pointed at it
	err := p.pollOnce(context.Background())                                                                                // one read
	if err == nil || !strings.Contains(err.Error(), "AccessDeniedException") || strings.Contains(err.Error(), "details") { // type yes, message no
		t.Errorf("err = %v", err) // wrong
	}
}

// TestPollOnlyOnDemand: the poller makes no calls until someone asks.
func TestPollOnlyOnDemand(t *testing.T) {
	var calls atomic.Int32                                                                             // call counter
	srv := fakeLogs(t, &calls)                                                                         // the fake API
	s := newStore(nil)                                                                                 // empty store
	p := &poller{store: s, creds: stubCreds{}, endpoint: srv.URL, client: srv.Client(), now: time.Now} // real clock
	ctx, cancel := context.WithCancel(context.Background())                                            // stop handle
	defer cancel()                                                                                     // stop the poller at the end
	go p.run(ctx)                                                                                      // start it

	time.Sleep(100 * time.Millisecond) // give it time to (wrongly) poll
	if calls.Load() != 0 {             // idle: nothing should happen
		t.Fatalf("polled while idle: %d calls", calls.Load()) // it did
	}
	s.ask(tokA, time.Now())                                // someone asks
	deadline := time.Now().Add(2 * time.Second)            // allow up to 2 s
	for calls.Load() == 0 && time.Now().Before(deadline) { // wait for the first read
		time.Sleep(10 * time.Millisecond) // short pause
	}
	if calls.Load() == 0 { // never polled
		t.Error("no poll after a question") // wrong
	}
}
