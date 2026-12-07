package main // same package, so the tests can use credSource directly

import (
	"context"           // a background context for get
	"net/http"          // the fake metadata service's handlers
	"net/http/httptest" // runs the fake service on loopback
	"strings"           // checks error text
	"testing"           // Go's test runner
	"time"              // expiry times
)

// fakeIMDS serves the three metadata paths the way EC2 does, counting how many
// times the keys were fetched. code and expires shape the credentials document.
func fakeIMDS(t *testing.T, code string, expires time.Time, fetches *int) *httptest.Server {
	mux := http.NewServeMux()                                                              // the fake service's routes
	mux.HandleFunc("PUT /latest/api/token", func(w http.ResponseWriter, r *http.Request) { // token endpoint
		if r.Header.Get("X-aws-ec2-metadata-token-ttl-seconds") == "" { // IMDSv2 requires a lifetime
			w.WriteHeader(http.StatusBadRequest) // refuse
			return                               // done
		}
		w.Write([]byte("TOKEN")) // a fixed token
	})
	mux.HandleFunc("GET /latest/meta-data/iam/security-credentials/", func(w http.ResponseWriter, r *http.Request) { // role list
		if r.Header.Get("X-aws-ec2-metadata-token") != "TOKEN" { // no valid token
			w.WriteHeader(http.StatusUnauthorized) // what IMDSv2 answers
			return                                 // done
		}
		w.Write([]byte("footprintz-origin")) // the one role
	})
	mux.HandleFunc("GET /latest/meta-data/iam/security-credentials/footprintz-origin", func(w http.ResponseWriter, r *http.Request) { // keys
		if r.Header.Get("X-aws-ec2-metadata-token") != "TOKEN" { // no valid token
			w.WriteHeader(http.StatusUnauthorized) // what IMDSv2 answers
			return                                 // done
		}
		*fetches++                                                                                                                                                             // count it
		w.Write([]byte(`{"Code":"` + code + `","AccessKeyId":"AKID","SecretAccessKey":"SECRET","Token":"SESSION","Expiration":"` + expires.UTC().Format(time.RFC3339) + `"}`)) // the document
	})
	srv := httptest.NewServer(mux) // start it on a loopback port
	t.Cleanup(srv.Close)           // stop it after the test
	return srv                     // its URL is srv.URL
}

// sourceFor returns a credSource pointed at a fake server.
func sourceFor(srv *httptest.Server) *credSource {
	return &credSource{base: srv.URL + "/latest", client: srv.Client()} // same paths as the real service
}

// TestCredsFetchAndCache: the first call fetches, a second call soon after uses the cache.
func TestCredsFetchAndCache(t *testing.T) {
	now := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)                     // a fixed clock
	fetches := 0                                                             // fetch counter
	src := sourceFor(fakeIMDS(t, "Success", now.Add(6*time.Hour), &fetches)) // keys valid for 6 h

	c, err := src.get(context.Background(), now) // first call
	if err != nil {                              // should work
		t.Fatal(err) // stop
	}
	if c.accessKeyID != "AKID" || c.secretKey != "SECRET" || c.sessionToken != "SESSION" { // all three parts
		t.Errorf("got %+v", c) // wrong keys
	}
	if _, err := src.get(context.Background(), now.Add(time.Hour)); err != nil { // an hour later
		t.Fatal(err) // stop
	}
	if fetches != 1 { // the second call must not fetch
		t.Errorf("fetches = %d, want 1", fetches) // it did
	}
}

// TestCredsRefresh: within 5 minutes of expiry, the keys are fetched again.
func TestCredsRefresh(t *testing.T) {
	now := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)                        // a fixed clock
	fetches := 0                                                                // fetch counter
	src := sourceFor(fakeIMDS(t, "Success", now.Add(10*time.Minute), &fetches)) // keys valid for 10 min
	src.get(context.Background(), now)                                          // first fetch
	src.get(context.Background(), now.Add(6*time.Minute))                       // 4 min left: under the 5-min margin
	if fetches != 2 {                                                           // must have fetched again
		t.Errorf("fetches = %d, want 2", fetches) // it didn't
	}
}

// TestCredsRejectFailure: a document whose Code isn't Success is refused and not cached.
func TestCredsRejectFailure(t *testing.T) {
	now := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)                                        // a fixed clock
	fetches := 0                                                                                // fetch counter
	src := sourceFor(fakeIMDS(t, "AssumeRoleUnauthorizedAccess", now.Add(time.Hour), &fetches)) // a failure code
	_, err := src.get(context.Background(), now)                                                // try
	if err == nil || !strings.Contains(err.Error(), "AssumeRoleUnauthorizedAccess") {           // refused, with the code
		t.Fatalf("err = %v", err) // wasn't; stop before reading err again
	}
	if strings.Contains(err.Error(), "SECRET") { // keys never appear in errors
		t.Error("error text contains the secret key") // they did
	}
	if src.cached.accessKeyID != "" { // nothing cached
		t.Error("failed credentials were cached") // something was
	}
}
