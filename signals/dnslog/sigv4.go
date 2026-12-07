// AWS Signature Version 4: signs a request so AWS accepts it. sigv4_test.go checks
// it against AWS's published test vectors.
package main // part of the footprintz-dnslog program

import (
	"crypto/hmac"   // keyed hashes for the signing key and signature
	"crypto/sha256" // SHA-256, the hash SigV4 uses throughout
	"encoding/hex"  // hashes and the signature are written as lowercase hex
	"net/http"      // the request being signed
	"net/url"       // query parameters
	"sort"          // headers and parameters are signed in sorted order
	"strings"       // building the canonical text
	"time"          // the signing date
)

const sigAlgorithm = "AWS4-HMAC-SHA256" // the only SigV4 algorithm name

// credentials are AWS keys; from IMDS they're temporary and come with a session token.
type credentials struct {
	accessKeyID  string    // public half of the key pair
	secretKey    string    // private half; only ever used to derive the signing key
	sessionToken string    // empty for long-term keys (as in the test vectors)
	expires      time.Time // when temporary keys stop working; zero for long-term keys
}

// signRequest adds X-Amz-Date, X-Amz-Security-Token (when there is a session token)
// and Authorization to req. body must be the exact bytes that will be sent.
func signRequest(req *http.Request, body []byte, creds credentials, region, service string, now time.Time) {
	amzDate := now.UTC().Format("20060102T150405Z") // e.g. 20150830T123600Z
	day := amzDate[:8]                              // e.g. 20150830
	req.Header.Set("X-Amz-Date", amzDate)           // signed, so AWS can reject old or replayed requests
	if creds.sessionToken != "" {                   // temporary keys
		req.Header.Set("X-Amz-Security-Token", creds.sessionToken) // AWS needs the token beside them
	}

	host := req.Host // the Host header Go will send
	if host == "" {  // not set by hand
		host = req.URL.Host // Go sends the URL's host
	}

	names := []string{"host"}                 // header names to sign, lowercase; Host isn't in req.Header
	values := map[string]string{"host": host} // and their values
	for name, vals := range req.Header {      // every other header on the request
		lower := strings.ToLower(name) // SigV4 signs names in lowercase
		if lower == "authorization" {  // never sign a signature left over from an earlier call
			continue // skip it
		}
		names = append(names, lower)                            // sign this header
		values[lower] = strings.Join(collapseSpaces(vals), ",") // repeated headers joined with commas
	}
	sort.Strings(names) // signed in alphabetical order

	var canonHeaders strings.Builder // one "name:value" line per header
	for _, n := range names {        // in sorted order
		canonHeaders.WriteString(n + ":" + values[n] + "\n") // each line ends with a newline
	}
	signedHeaders := strings.Join(names, ";") // e.g. host;x-amz-date

	path := req.URL.EscapedPath() // the path as sent, percent-encoded
	if path == "" {               // no path at all
		path = "/" // signs as the root
	}

	canonical := strings.Join([]string{ // the request reduced to a fixed text form
		req.Method,                      // e.g. POST
		path,                            // e.g. /
		canonicalQuery(req.URL.Query()), // sorted, encoded query string
		canonHeaders.String(),           // header lines (each ends with \n, so a blank line follows)
		signedHeaders,                   // which headers were signed
		hashHex(body),                   // SHA-256 of the body
	}, "\n")

	scope := day + "/" + region + "/" + service + "/aws4_request" // what the signature is valid for
	toSign := strings.Join([]string{                              // the text that gets signed
		sigAlgorithm,               // algorithm name
		amzDate,                    // full timestamp
		scope,                      // date/region/service
		hashHex([]byte(canonical)), // hash of the canonical request
	}, "\n")

	key := hmacSHA256([]byte("AWS4"+creds.secretKey), day)   // signing key, step 1: the date
	key = hmacSHA256(key, region)                            // step 2: the region
	key = hmacSHA256(key, service)                           // step 3: the service
	key = hmacSHA256(key, "aws4_request")                    // step 4: a fixed terminator
	signature := hex.EncodeToString(hmacSHA256(key, toSign)) // the signature itself

	req.Header.Set("Authorization", sigAlgorithm+ // the header AWS checks
		" Credential="+creds.accessKeyID+"/"+scope+ // which key, and its scope
		", SignedHeaders="+signedHeaders+ // which headers were covered
		", Signature="+signature) // the result
}

// canonicalQuery sorts parameters by name, then value, and percent-encodes them the
// way SigV4 expects (spaces as %20, not +).
func canonicalQuery(q url.Values) string {
	keys := make([]string, 0, len(q)) // parameter names
	for k := range q {                // collect them
		keys = append(keys, k) // add one
	}
	sort.Strings(keys) // by name

	var parts []string       // "name=value" pairs
	for _, k := range keys { // each name in order
		vals := append([]string(nil), q[k]...) // copy, so sorting doesn't change the request
		sort.Strings(vals)                     // repeated names: by value
		for _, v := range vals {               // each value
			parts = append(parts, sigEscape(k)+"="+sigEscape(v)) // encoded pair
		}
	}
	return strings.Join(parts, "&") // empty string when there are none
}

// sigEscape percent-encodes everything except letters, digits and - _ . ~
func sigEscape(s string) string {
	return strings.ReplaceAll(url.QueryEscape(s), "+", "%20") // QueryEscape writes spaces as +
}

// collapseSpaces trims each value and squeezes runs of spaces to one, as SigV4 requires.
func collapseSpaces(vals []string) []string {
	out := make([]string, len(vals)) // same number of values
	for i, v := range vals {         // each value
		out[i] = strings.Join(strings.Fields(v), " ") // split on whitespace, rejoin with single spaces
	}
	return out // the cleaned values
}

// hashHex returns the lowercase hex SHA-256 of b.
func hashHex(b []byte) string {
	sum := sha256.Sum256(b)           // 32-byte hash
	return hex.EncodeToString(sum[:]) // 64 hex characters
}

// hmacSHA256 returns HMAC-SHA256 of data under key.
func hmacSHA256(key []byte, data string) []byte {
	mac := hmac.New(sha256.New, key) // keyed hash
	mac.Write([]byte(data))          // feed the data (never fails)
	return mac.Sum(nil)              // 32-byte result
}
