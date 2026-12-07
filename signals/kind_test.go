package main // same package, so the tests can call the parsers directly

import (
	"fmt"               // builds synthetic lists
	"net/http/httptest" // fake requests and a recorder for the answer
	"net/netip"         // test addresses
	"strings"           // builds lists in memory
	"testing"           // Go's test runner
)

// hostingList returns n valid bgp.tools lines numbered from 1, plus the extra lines given.
func hostingList(n int, extra ...string) string {
	var b strings.Builder
	for i := n; i >= 1; i-- { // reverse order, so the parser must sort
		fmt.Fprintf(&b, "AS%d,\"Host %d, Inc.\"\n", i, i)
	}
	for _, line := range extra {
		b.WriteString(line + "\n")
	}
	return b.String()
}

// torDoc returns an Onionoo-style document with n exit relays in 198.51.100.0/24 and
// 2001:db8::/32, plus the extra relay objects given (as raw JSON).
func torDoc(n int, extra ...string) string {
	var relays []string
	for i := 0; i < n; i++ {
		relays = append(relays, fmt.Sprintf(`{"or_addresses":["198.51.%d.%d:9001","[2001:db8::%x]:443"],"exit_addresses":["198.51.%d.%d"],"nickname":"r%d"}`,
			100+i/250, i%250, i, 100+i/250, i%250, i)) // unknown fields like nickname must be ignored
	}
	relays = append(relays, extra...)
	return `{"version":"8.0","relays_published":"2026-12-06 09:00:00","relays":[` + strings.Join(relays, ",\n") + `],"bridges":[]}`
}

// TestParseHostingASNs: numbers are read, sorted and de-duplicated; bad lines skipped.
func TestParseHostingASNs(t *testing.T) {
	s, err := parseHostingASNs(strings.NewReader(hostingList(hostingMinEntries,
		"AS396982,Google Cloud Platform", // a real-looking entry
		"AS5,duplicate of 5",             // a repeat
		"16509,no AS prefix",             // malformed: skipped
		"AS0,zero",                       // AS0: skipped
		"ASx1,not digits",                // malformed: skipped
	)))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if len(s.asns) != hostingMinEntries+1 { // 1000 + 396982, repeat dropped
		t.Errorf("got %d entries, want %d", len(s.asns), hostingMinEntries+1)
	}
	for _, asn := range []uint32{1, 5, hostingMinEntries, 396982} {
		if !s.contains(asn) {
			t.Errorf("missing AS%d", asn)
		}
	}
	for _, asn := range []uint32{0, 16509, hostingMinEntries + 1} {
		if s.contains(asn) {
			t.Errorf("unexpected AS%d", asn)
		}
	}
	if _, err := parseHostingASNs(strings.NewReader(hostingList(50))); err == nil { // a truncated download
		t.Error("50-line list accepted")
	}
	var none *asnSet // no list loaded
	if none.contains(1) {
		t.Error("nil set contains AS1")
	}
}

// TestParseTorExits: exit and relay addresses are collected; bad input is refused.
func TestParseTorExits(t *testing.T) {
	s, err := parseTorExits(strings.NewReader(torDoc(torMinRelays,
		`{"or_addresses":["[2001:67c:e60:c0c:192:42:116:54]:443","192.42.116.54:9001"],"exit_addresses":["192.42.116.54"]}`, // like the 2026-12-04 test exit
		`{"or_addresses":["185.220.101.186:10186","[2a0b:f4c2:1::186]:10186"],"exit_addresses":["185.220.101.186"]}`,        // IPv6 exit traffic leaves from another address in its /64
		`{"or_addresses":["not-an-address"],"exit_addresses":["999.1.1.1"]}`,                                                // junk addresses: skipped
		`{"or_addresses":[]}`, // no exit_addresses field
	)))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	for _, a := range []string{"198.51.100.0", "2001:db8::1", "192.42.116.54", "2001:67c:e60:c0c:192:42:116:54", "::ffff:192.42.116.54",
		"2a0b:f4c2:1::1",                    // that relay's exit traffic: same /64 as its listed address
		"2a0b:f4c2:1:0:ffff:ffff:ffff:ffff", // last address in that /64
	} {
		if !s.contains(netip.MustParseAddr(a)) {
			t.Errorf("missing %s", a)
		}
	}
	for _, a := range []string{
		"203.0.113.9",      // never listed
		"185.220.101.1",    // IPv4 is matched exactly, never by block
		"2a0b:f4c2:1:1::1", // the next /64 over
		"2a0b:f4c2:2::1",   // a different block in the same network
	} {
		if s.contains(netip.MustParseAddr(a)) {
			t.Errorf("unexpected %s", a)
		}
	}
	for name, doc := range map[string]string{
		"too few relays": torDoc(10),
		"not JSON":       "<html>maintenance</html>",
		"cut off":        torDoc(torMinRelays)[:5000],
	} {
		if _, err := parseTorExits(strings.NewReader(doc)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

// TestNetworkKind: tor beats hosting; isp only when both lists are loaded and an address is known.
func TestNetworkKind(t *testing.T) {
	hosting, _ := parseHostingASNs(strings.NewReader(hostingList(hostingMinEntries, "AS16509,Amazon")))
	tor, _ := parseTorExits(strings.NewReader(torDoc(torMinRelays)))
	exit := netip.MustParseAddr("198.51.100.7") // in the Tor set
	home := netip.MustParseAddr("203.0.113.9")  // not in it
	both := lookups{hosting: hosting, tor: tor}

	cases := []struct {
		name     string
		addr     netip.Addr
		haveAddr bool
		asn      uint32
		lk       lookups
		want     string // "" means null
	}{
		{"Tor exit on a hosting ASN", exit, true, 16509, both, "tor"},
		{"cloud server", home, true, 16509, both, "hosting"},
		{"home ISP", home, true, 21928, both, "isp"},
		{"no address: hosting still known", netip.Addr{}, false, 16509, both, "hosting"},
		{"no address: can't say isp", netip.Addr{}, false, 21928, both, ""},
		{"Tor list missing: can't say isp", home, true, 21928, lookups{hosting: hosting}, ""},
		{"hosting list missing: Tor still found", exit, true, 21928, lookups{tor: tor}, "tor"},
		{"hosting list missing: can't say isp", home, true, 21928, lookups{tor: tor}, ""},
		{"no lists", home, true, 21928, lookups{}, ""},
	}
	for _, c := range cases {
		got := networkKind(c.addr, c.haveAddr, c.asn, c.lk)
		if (got == nil && c.want != "") || (got != nil && *got != c.want) {
			t.Errorf("%s: got %v, want %q", c.name, got, c.want)
		}
	}
}

// TestKindInAnswer: with all three lists loaded, a Tor exit over IPv6 is tagged tor in the JSON.
func TestKindInAnswer(t *testing.T) {
	hosting, _ := parseHostingASNs(strings.NewReader(hostingList(hostingMinEntries)))
	tor, _ := parseTorExits(strings.NewReader(torDoc(torMinRelays)))
	hostingASNs.cur.Store(hosting) // install them as the running lists
	torExits.cur.Store(tor)
	t.Cleanup(func() { hostingASNs.cur.Store(nil); torExits.cur.Store(nil) }) // other tests expect no lists

	req := httptest.NewRequest("GET", signalsPath, nil)
	req.Header.Set(hdrAddress, "2001:db8::2a:51234") // relay 42's IPv6 address, with a port
	req.Header.Set(hdrASN, "4200000002")
	rec := httptest.NewRecorder()
	newMux().ServeHTTP(rec, req)
	want := `{"ipVersion":6,"network":{"asn":4200000002,"name":null,"kind":"tor"},"location":null,"tls":null,"http":null}`
	if got := strings.TrimSpace(rec.Body.String()); got != want {
		t.Errorf("\n got  %s\n want %s", got, want)
	}
}
