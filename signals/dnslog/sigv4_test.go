package main // same package, so the tests can call signRequest directly

import (
	"net/http" // builds the test requests
	"strings"  // substring check
	"testing"  // Go's test runner
	"time"     // the test vectors' fixed date
)

// AWS's published SigV4 test suite uses these keys, date, region and service.
var (
	vectorCreds = credentials{accessKeyID: "AKIDEXAMPLE", secretKey: "wJalrXUtnFEMI/K7MDENG+bPxRfiCYEXAMPLEKEY"} // example keys from the suite
	vectorTime  = time.Date(2015, 8, 30, 12, 36, 0, 0, time.UTC)                                                 // 20150830T123600Z
)

// TestSignVectors: the Authorization header matches the suite's expected value exactly.
func TestSignVectors(t *testing.T) {
	cases := []struct{ name, method, url, want string }{
		{ // get-vanilla: no query, no body
			"get-vanilla", "GET", "https://example.amazonaws.com/",
			"AWS4-HMAC-SHA256 Credential=AKIDEXAMPLE/20150830/us-east-1/service/aws4_request, SignedHeaders=host;x-amz-date, Signature=5fa00fa31553b73ebf1942676e86291e8372ff2a2260956d9b8aae1d763fbf31",
		},
		{ // get-vanilla-query-order-key-case: parameters must be sorted
			"get-vanilla-query-order-key-case", "GET", "https://example.amazonaws.com/?Param2=value2&Param1=value1",
			"AWS4-HMAC-SHA256 Credential=AKIDEXAMPLE/20150830/us-east-1/service/aws4_request, SignedHeaders=host;x-amz-date, Signature=b97d918cfa904a5beff61c982a1b6f458b799221646efd99d3219ec94cdf2500",
		},
		{ // post-vanilla: POST with an empty body
			"post-vanilla", "POST", "https://example.amazonaws.com/",
			"AWS4-HMAC-SHA256 Credential=AKIDEXAMPLE/20150830/us-east-1/service/aws4_request, SignedHeaders=host;x-amz-date, Signature=5da7c1a2acd57cee7505fc6676e4e544621c30862966e37dddb68e92efbe5d6b",
		},
	}
	for _, c := range cases { // each vector
		req, err := http.NewRequest(c.method, c.url, nil) // the request, no body
		if err != nil {                                   // a bad URL in the table
			t.Fatal(err) // stop: the test itself is broken
		}
		signRequest(req, nil, vectorCreds, "us-east-1", "service", vectorTime) // sign it
		if got := req.Header.Get("Authorization"); got != c.want {             // compare with the suite
			t.Errorf("%s:\n got  %s\n want %s", c.name, got, c.want) // show both on failure
		}
	}
}

// TestSignSessionToken: temporary keys add the token header and sign it.
func TestSignSessionToken(t *testing.T) {
	req, _ := http.NewRequest("POST", "https://logs.us-east-1.amazonaws.com/", nil) // a Logs request
	creds := vectorCreds                                                            // copy of the example keys
	creds.sessionToken = "TOKEN"                                                    // made temporary
	signRequest(req, nil, creds, "us-east-1", "logs", vectorTime)                   // sign it
	if req.Header.Get("X-Amz-Security-Token") != "TOKEN" {                          // the token travels with the request
		t.Error("session token header missing") // it didn't
	}
	want := "SignedHeaders=host;x-amz-date;x-amz-security-token,"             // the token is covered by the signature
	if got := req.Header.Get("Authorization"); !strings.Contains(got, want) { // check the signed-header list
		t.Errorf("Authorization %q lacks %q", got, want) // it isn't
	}
}

// TestSignTwice: signing the same request again gives the same header (the old
// Authorization is not signed into the new one).
func TestSignTwice(t *testing.T) {
	req, _ := http.NewRequest("GET", "https://example.amazonaws.com/", nil) // get-vanilla again
	signRequest(req, nil, vectorCreds, "us-east-1", "service", vectorTime)  // first signature
	first := req.Header.Get("Authorization")                                // keep it
	signRequest(req, nil, vectorCreds, "us-east-1", "service", vectorTime)  // sign again
	if got := req.Header.Get("Authorization"); got != first {               // must not change
		t.Errorf("second signature differs:\n %s\n %s", first, got) // it did
	}
}
