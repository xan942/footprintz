package main // same package, so the tests can call nameResolver directly

import "testing" // Go's test runner

// TestNameResolver: each kind, and the order they're decided in.
func TestNameResolver(t *testing.T) {
	cases := []struct {
		label       string // what the case shows
		asn, viewer uint32 // resolver ASN, visitor ASN
		wantKind    string // expected kind
		wantName    string // expected name ("" = null)
	}{
		{"public", 13335, 21928, "public", "Cloudflare"},                  // Cloudflare DNS from a T-Mobile phone
		{"provider", 21928, 21928, "provider", ""},                        // T-Mobile's own resolver (no names list in this test)
		{"provider beats public", 13335, 13335, "provider", "Cloudflare"}, // WARP user on Cloudflare DNS
		{"other", 64500, 21928, "other", ""},                              // some other network
		{"unknown", 0, 21928, "unknown", ""},                              // address not in the table
		{"viewer unknown", 15169, 0, "public", "Google"},                  // no CloudFront ASN header
	}
	for _, c := range cases { // each case
		r := nameResolver(c.asn, c.viewer, nil) // no RIPE list loaded
		name := ""                              // null as empty
		if r.Name != nil {                      // a name was given
			name = *r.Name // read it
		}
		if r.ASN != c.asn || r.Kind != c.wantKind || name != c.wantName { // compare
			t.Errorf("%s: got %+v (name %q)", c.label, r, name) // mismatch
		}
	}
}
