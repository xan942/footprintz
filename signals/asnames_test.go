package main // same package, so the tests can call the parser directly

import (
	"fmt"               // builds synthetic list lines
	"net/http/httptest" // fake requests and a recorder for the answer
	"strings"           // builds lists in memory
	"testing"           // Go's test runner
)

// TestCleanASName: the display name drops the handle, the " - " separator and the country code.
func TestCleanASName(t *testing.T) {
	cases := []struct{ in, want string }{
		{"T-MOBILE-AS21928 - T-Mobile USA, Inc., US", "T-Mobile USA, Inc."},         // handle - organisation, country
		{"DTAG Deutsche Telekom AG, DE", "Deutsche Telekom AG"},                     // no separator
		{`VLADIVOSTOK-AS JSC "ER-Telecom Holding", RU`, `JSC "ER-Telecom Holding"`}, // quotes kept
		{"hostimux Egemen Sener, TR", "Egemen Sener"},                               // lower-case handle
		{"LONELY-HANDLE, US", "LONELY-HANDLE"},                                      // no organisation: the handle
		{"AS-X - Société Générale, FR", "Société Générale"},                         // accents kept
		{"AS-X - Bad\x00Name, US", ""},                                              // control character: rejected
		{"AS-X - \xff\xfe, US", ""},                                                 // broken UTF-8: rejected
		{"AS-X - " + strings.Repeat("é", 60) + ", FR", strings.Repeat("é", 50)},     // capped at 100 bytes, on a character boundary
	}
	for _, c := range cases {
		if got := cleanASName(c.in); got != c.want {
			t.Errorf("cleanASName(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

// bigList returns n valid lines numbered from 1, plus the extra lines given.
func bigList(n int, extra ...string) string {
	var b strings.Builder
	for i := n; i >= 1; i-- { // written in reverse, so the parser must sort
		fmt.Fprintf(&b, "%d HANDLE-%d - Network %d, US\n", i, i, i)
	}
	for _, line := range extra {
		b.WriteString(line + "\n")
	}
	return b.String()
}

// TestParseASNames: a full list parses, sorts, skips bad lines and keeps the first of a repeated number.
func TestParseASNames(t *testing.T) {
	list := bigList(asnMinEntries,
		"4200000000 BIG - Highest Private, US", // a large 32-bit number
		"12a4 BAD - Not A Number, US",          // malformed: skipped
		"0 ZERO - AS Zero, US",                 // AS0: skipped
		"7 DUP - Repeated Seven, US",           // repeat of 7: the earlier line wins
	)
	tbl, err := parseASNames(strings.NewReader(list))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	for asn, want := range map[uint32]string{1: "Network 1", 7: "Network 7", asnMinEntries: fmt.Sprintf("Network %d", asnMinEntries), 4200000000: "Highest Private"} {
		if got := tbl.name(asn); got == nil || *got != want {
			t.Errorf("name(%d) = %v, want %q", asn, got, want)
		}
	}
	for _, asn := range []uint32{0, asnMinEntries + 1, 4294967295} { // numbers not in the list
		if got := tbl.name(asn); got != nil {
			t.Errorf("name(%d) = %q, want nil", asn, *got)
		}
	}
	var none *asnTable // no list loaded
	if got := none.name(1); got != nil {
		t.Errorf("nil table returned %q", *got)
	}
}

// TestParseRejects: a short list or an overlong line is refused, so the previous list stays.
func TestParseRejects(t *testing.T) {
	if _, err := parseASNames(strings.NewReader(bigList(100))); err == nil { // a truncated download
		t.Error("100-line list accepted")
	}
	if _, err := parseASNames(strings.NewReader("<html>error page</html>\n")); err == nil { // the wrong file
		t.Error("HTML page accepted")
	}
	long := bigList(asnMinEntries, "1 X - "+strings.Repeat("a", 5000)+", US") // a line over 4 KB
	if _, err := parseASNames(strings.NewReader(long)); err == nil {
		t.Error("overlong line accepted")
	}
}

// TestNameInAnswer: with a list loaded, the answer carries the network name.
func TestNameInAnswer(t *testing.T) {
	tbl, err := parseASNames(strings.NewReader(bigList(asnMinEntries, "4200000001 T-MOBILE-AS21928 - T-Mobile USA, Inc., US")))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	asNames.cur.Store(tbl)                       // install it as the running list
	t.Cleanup(func() { asNames.cur.Store(nil) }) // other tests expect no list

	req := httptest.NewRequest("GET", signalsPath, nil)
	req.Header.Set(hdrASN, "4200000001")
	rec := httptest.NewRecorder()
	newMux().ServeHTTP(rec, req)
	want := `{"ipVersion":null,"network":{"asn":4200000001,"name":"T-Mobile USA, Inc.","kind":null},"location":null,"tls":null,"http":null}`
	if got := strings.TrimSpace(rec.Body.String()); got != want {
		t.Errorf("\n got  %s\n want %s", got, want)
	}
}
