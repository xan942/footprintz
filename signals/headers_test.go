package main // same package, so the tests can call newMux()

import (
	"net/http"          // header sets
	"net/http/httptest" // fake requests and a recorder for the answer
	"strings"           // trims the trailing newline from the body
	"testing"           // Go's test runner
)

// TestHeaderSets: each set of CloudFront headers gives the expected JSON answer.
// Addresses are from the documentation ranges (198.51.100.0/24, 2001:db8::/32).
func TestHeaderSets(t *testing.T) {
	cases := []struct {
		name    string            // what the set stands for
		headers map[string]string // headers CloudFront would send
		want    string            // exact JSON answer
	}{
		{
			name: "Firefox, IPv6, HTTP/2",
			headers: map[string]string{
				hdrAddress: "2001:db8:85a3::8a2e:370:7334:51234",
				hdrASN:     "7922",
				hdrCountry: "US",
				hdrRegion:  "CA",
				hdrCity:    "San Francisco",
				hdrPostal:  "94103",
				hdrTLS:     "TLSv1.3:TLS_AES_128_GCM_SHA256:fullHandshake",
				hdrHTTP:    "2.0",
			},
			want: `{"ipVersion":6,"network":{"asn":7922,"name":null,"kind":null},"location":{"country":"US","region":"CA","city":"San Francisco","postal":"94103"},"tls":{"version":"TLSv1.3","cipher":"TLS_AES_128_GCM_SHA256"},"http":"2.0"}`,
		},
		{
			name: "Chromium, IPv4, HTTP/3, accented city",
			headers: map[string]string{
				hdrAddress: "198.51.100.10:46532",
				hdrASN:     "3320",
				hdrCountry: "DE",
				hdrRegion:  "BY",
				hdrCity:    "München",
				hdrPostal:  "80331",
				hdrTLS:     "TLSv1.3:TLS_AES_256_GCM_SHA384:sessionResumed",
				hdrHTTP:    "3.0",
			},
			want: `{"ipVersion":4,"network":{"asn":3320,"name":null,"kind":null},"location":{"country":"DE","region":"BY","city":"München","postal":"80331"},"tls":{"version":"TLSv1.3","cipher":"TLS_AES_256_GCM_SHA384"},"http":"3.0"}`,
		},
		{
			name: "curl over HTTP/1.1 with TLS 1.2, no city or postal code",
			headers: map[string]string{
				hdrAddress: "198.51.100.77:60000",
				hdrASN:     "16509",
				hdrCountry: "US",
				hdrRegion:  "OH",
				hdrTLS:     "TLSv1.2:ECDHE-RSA-AES128-GCM-SHA256:fullHandshake",
				hdrHTTP:    "1.1",
			},
			want: `{"ipVersion":4,"network":{"asn":16509,"name":null,"kind":null},"location":{"country":"US","region":"OH","city":null,"postal":null},"tls":{"version":"TLSv1.2","cipher":"ECDHE-RSA-AES128-GCM-SHA256"},"http":"1.1"}`,
		},
		{
			name: "Tor exit, IPv4, Netherlands",
			headers: map[string]string{
				hdrAddress: "198.51.100.106:443",
				hdrASN:     "215125",
				hdrCountry: "NL",
				hdrRegion:  "NH",
				hdrCity:    "Amsterdam",
				hdrPostal:  "1012 AB",
				hdrTLS:     "TLSv1.3:TLS_AES_128_GCM_SHA256:fullHandshake",
				hdrHTTP:    "2.0",
			},
			want: `{"ipVersion":4,"network":{"asn":215125,"name":null,"kind":null},"location":{"country":"NL","region":"NH","city":"Amsterdam","postal":"1012 AB"},"tls":{"version":"TLSv1.3","cipher":"TLS_AES_128_GCM_SHA256"},"http":"2.0"}`,
		},
		{
			name:    "no CloudFront headers",
			headers: map[string]string{},
			want:    `{"ipVersion":null,"network":null,"location":null,"tls":null,"http":null}`,
		},
		{
			name: "every header malformed",
			headers: map[string]string{
				hdrAddress: "not-an-address:1234",
				hdrASN:     "12a4",
				hdrCountry: "usa",
				hdrRegion:  "c<a",
				hdrCity:    "<script>",
				hdrPostal:  "1234567890123",
				hdrTLS:     "SSLv3:RC4 MD5:fullHandshake",
				hdrHTTP:    "9.9",
			},
			want: `{"ipVersion":null,"network":null,"location":null,"tls":null,"http":null}`,
		},
	}
	for _, c := range cases { // run each set
		t.Run(c.name, func(t *testing.T) {
			req := httptest.NewRequest("GET", signalsPath, nil) // fake request
			for k, v := range c.headers {                       // add the set's headers
				req.Header.Set(k, v)
			}
			rec := httptest.NewRecorder()               // captures the answer
			newMux().ServeHTTP(rec, req)                // through the real routes
			got := strings.TrimSpace(rec.Body.String()) // body without the trailing newline
			if got != c.want {
				t.Errorf("\n got  %s\n want %s", got, c.want)
			}
		})
	}
}

// TestEdgeValues: single values at the limits of what each check accepts.
func TestEdgeValues(t *testing.T) {
	if v := ipVersion(readAddress("[2001:db8::1]:443")); v == nil || *v != 6 { // bracketed IPv6 with port
		t.Errorf("bracketed IPv6: got %v, want 6", v)
	}
	if v := ipVersion(readAddress("::ffff:198.51.100.1:443")); v == nil || *v != 4 { // IPv4 written in IPv6 form counts as IPv4
		t.Errorf("IPv4-mapped: got %v, want 4", v)
	}
	if v := ipVersion(readAddress("fe80::1%eth0:443")); v != nil { // link-local with an interface suffix: never from CloudFront
		t.Errorf("zoned address: got %v, want nil", *v)
	}
	if n := readNetwork("4294967295", nil); n == nil || n.ASN != 4294967295 { // largest 32-bit AS number
		t.Errorf("max ASN: got %v", n)
	}
	if n := readNetwork("4294967296", nil); n != nil { // one past 32 bits
		t.Errorf("ASN overflow: got %v, want nil", n)
	}
	if n := readNetwork("0", nil); n != nil { // AS0 is reserved
		t.Errorf("AS0: got %v, want nil", n)
	}
	if v := readTLS("TLSv1.3"); v == nil || *v.Version != "TLSv1.3" || v.Cipher != nil { // version with no cipher part
		t.Errorf("version only: got %+v", v)
	}
	h := http.Header{}          // only one location part present
	h.Set(hdrCountry, "JP")     // a valid country
	h.Set(hdrCity, "Tokyo\x00") // a city with a control character
	loc := readLocation(h)
	if loc == nil || *loc.Country != "JP" || loc.City != nil { // country kept, bad city dropped
		t.Errorf("partial location: got %+v", loc)
	}
}
