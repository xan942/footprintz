package main // same package, so the tests can call the parser directly

import (
	"bytes"         // builds gzip files in memory
	"compress/gzip" // compresses the test tables
	"net/netip"     // test addresses
	"os"            // reads the real file, when present
	"strings"       // joins test lines
	"testing"       // Go's test runner
)

// gz returns the lines joined and gzip-compressed, like the downloaded file.
func gz(t *testing.T, lines ...string) *bytes.Reader {
	var b bytes.Buffer                                                           // compressed output
	w := gzip.NewWriter(&b)                                                      // compressor
	if _, err := w.Write([]byte(strings.Join(lines, "\n") + "\n")); err != nil { // the text
		t.Fatal(err) // stop
	}
	w.Close()                         // finish the gzip stream
	return bytes.NewReader(b.Bytes()) // ready to parse
}

// sample is a small table in iptoasn's format, using documentation ranges.
var sample = []string{
	"192.0.2.0\t192.0.2.127\t64500\tZZ\tTEST-A - Test A",                            // first half of a /24
	"192.0.2.128\t192.0.2.255\t64500\tZZ\tTEST-A - Test A",                          // second half, same ASN: merged
	"198.51.100.0\t198.51.100.255\t0\tNone\tNot routed",                             // skipped
	"203.0.113.0\t203.0.113.255\t64501\tZZ\tTEST-B - Test B",                        // another network
	"2001:db8::\t2001:db8:0:ffff:ffff:ffff:ffff:ffff\t64502\tZZ\tTEST-C - Test C",   // IPv6
	"2001:db8:2::\t2001:db8:2:ffff:ffff:ffff:ffff:ffff\t64502\tZZ\tTEST-C - Test C", // a gap before it: kept separate
}

// TestIP2ASNLookup: addresses inside, between and outside ranges.
func TestIP2ASNLookup(t *testing.T) {
	tab, err := parseIP2ASN(gz(t, sample...), 1) // parse, any length allowed
	if err != nil {                              // should parse
		t.Fatal(err) // stop
	}
	if len(tab.v4) != 2 || len(tab.v6) != 2 { // merged halves, skipped "Not routed"
		t.Errorf("ranges: %d IPv4, %d IPv6; want 2, 2", len(tab.v4), len(tab.v6)) // wrong
	}
	cases := []struct {
		addr string // address looked up
		want uint32 // expected ASN
	}{
		{"192.0.2.0", 64500},          // first address
		{"192.0.2.200", 64500},        // inside the merged range
		{"198.51.100.7", 0},           // not routed
		{"203.0.113.255", 64501},      // last address
		{"10.0.0.1", 0},               // before every range
		{"255.255.255.255", 0},        // after every range
		{"::ffff:203.0.113.5", 64501}, // IPv4 written as IPv6
		{"2001:db8::53", 64502},       // IPv6 inside
		{"2001:db8:0:1::", 64502},     // IPv6 inside, high bits
		{"2001:db8:1::1", 0},          // IPv6 in the gap
		{"2001:db8:2::1", 64502},      // IPv6 second range
		{"2001:db8:3::1", 0},          // IPv6 after
		{"2001:db7::1", 0},            // IPv6 before
	}
	for _, c := range cases { // each address
		if got := tab.lookup(netip.MustParseAddr(c.addr)); got != c.want { // look it up
			t.Errorf("%s: %d, want %d", c.addr, got, c.want) // wrong
		}
	}
	var none *asnTable                                      // no table loaded
	if none.lookup(netip.MustParseAddr("192.0.2.1")) != 0 { // nil-safe
		t.Error("nil table gave an ASN") // wrong
	}
}

// TestIP2ASNReject: broken files are refused as a whole.
func TestIP2ASNReject(t *testing.T) {
	if _, err := parseIP2ASN(gz(t, sample...), 100); err == nil { // too few lines
		t.Error("short file accepted") // wrong
	}
	if _, err := parseIP2ASN(gz(t, sample[3], sample[0]), 1); err == nil { // out of order
		t.Error("unsorted file accepted") // wrong
	}
	if _, err := parseIP2ASN(gz(t, append(sample, "garbage", "more garbage")...), 1); err == nil { // 2 of 8 malformed
		t.Error("malformed file accepted") // wrong
	}
	if _, err := parseIP2ASN(strings.NewReader("not gzip"), 1); err == nil { // not compressed
		t.Error("plain text accepted") // wrong
	}
}

// TestIP2ASNReal: when IP2ASN_FILE names a downloaded copy, the known resolvers map
// to the expected networks. Skipped otherwise.
func TestIP2ASNReal(t *testing.T) {
	path := os.Getenv("IP2ASN_FILE") // set by hand to run this test
	if path == "" {                  // not set
		t.Skip("IP2ASN_FILE not set") // skip quietly
	}
	f, err := os.Open(path) // the real file
	if err != nil {         // missing
		t.Fatal(err) // stop
	}
	defer f.Close()                            // close at the end
	tab, err := parseIP2ASN(f, ip2asnMinLines) // the real limits
	if err != nil {                            // should pass
		t.Fatal(err) // stop
	}
	t.Logf("%d IPv4 and %d IPv6 ranges", len(tab.v4), len(tab.v6)) // sizes after merging
	for addr, want := range map[string]uint32{                     // public resolvers
		"1.1.1.1": 13335, "8.8.8.8": 15169, "9.9.9.9": 19281, "2001:4860:4860::8888": 15169, "2620:fe::fe": 19281,
	} {
		if got := tab.lookup(netip.MustParseAddr(addr)); got != want { // look it up
			t.Errorf("%s: %d, want %d", addr, got, want) // wrong
		}
	}
}
