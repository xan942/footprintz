// Instance credentials from IMDSv2: the EC2 metadata service hands out the origin
// role's temporary keys. They're cached and fetched again shortly before they expire.
package main // part of the footprintz-dnslog program

import (
	"context"       // cancels a fetch that takes too long
	"encoding/json" // the credentials document is JSON
	"errors"        // error values
	"fmt"           // error messages
	"io"            // reading response bodies
	"net/http"      // talking to the metadata service
	"net/url"       // escaping the role name in the path
	"strings"       // trimming the role name
	"sync"          // one fetch at a time
	"time"          // expiry and timeouts
)

const (
	imdsBase       = "http://169.254.169.254/latest" // the metadata service, reachable only from inside the instance
	imdsTokenTTL   = "300"                           // session token lifetime in seconds (each fetch gets a new one)
	refreshBefore  = 5 * time.Minute                 // fetch new keys when the cached ones have less than this left
	imdsMaxBody    = 64 << 10                        // 64 KB: far more than any metadata answer
	imdsReqTimeout = 3 * time.Second                 // the whole fetch (token, role, keys) must finish in this time
)

// credSource fetches and caches instance credentials.
type credSource struct {
	base   string       // metadata service URL; tests point it at a fake server
	client *http.Client // HTTP client with no proxy
	mu     sync.Mutex   // guards cached; also stops two fetches at once
	cached credentials  // the last keys fetched
}

// newCredSource returns a source that talks to the real metadata service.
func newCredSource() *credSource {
	return &credSource{
		base:   imdsBase,                                             // the real service
		client: &http.Client{Transport: &http.Transport{Proxy: nil}}, // direct: a proxy setting must never see these requests
	}
}

// get returns valid credentials, fetching new ones when the cached keys are missing
// or close to expiry.
func (c *credSource) get(ctx context.Context, now time.Time) (credentials, error) {
	c.mu.Lock()         // one caller at a time
	defer c.mu.Unlock() // released on return

	if c.cached.accessKeyID != "" && now.Add(refreshBefore).Before(c.cached.expires) { // cached keys still have time left
		return c.cached, nil // use them
	}

	ctx, cancel := context.WithTimeout(ctx, imdsReqTimeout) // cap the whole fetch
	defer cancel()                                          // free the timer

	token, err := c.call(ctx, http.MethodPut, "/api/token", "") // step 1: a session token (IMDSv2)
	if err != nil {                                             // no token, no metadata
		return credentials{}, fmt.Errorf("imds token: %w", err) // say which step failed
	}

	roles, err := c.call(ctx, http.MethodGet, "/meta-data/iam/security-credentials/", token) // step 2: the role's name
	if err != nil {                                                                          // no role attached, or IMDS down
		return credentials{}, fmt.Errorf("imds role: %w", err) // say which step failed
	}
	role := strings.TrimSpace(strings.SplitN(roles, "\n", 2)[0]) // an instance has one role; take the first line
	if role == "" {                                              // empty answer
		return credentials{}, errors.New("imds role: none attached") // nothing to fetch
	}

	doc, err := c.call(ctx, http.MethodGet, "/meta-data/iam/security-credentials/"+url.PathEscape(role), token) // step 3: the keys
	if err != nil {                                                                                             // fetch failed
		return credentials{}, fmt.Errorf("imds credentials: %w", err) // say which step failed
	}

	var body struct { // the fields used from the credentials document
		Code            string // "Success" when the keys are usable
		AccessKeyId     string // public half
		SecretAccessKey string // private half
		Token           string // session token
		Expiration      string // RFC 3339 time
	}
	if err := json.Unmarshal([]byte(doc), &body); err != nil { // parse it
		return credentials{}, fmt.Errorf("imds credentials: %w", err) // not JSON
	}
	if body.Code != "Success" || body.AccessKeyId == "" || body.SecretAccessKey == "" || body.Token == "" { // incomplete or failed
		return credentials{}, fmt.Errorf("imds credentials: code %q", body.Code) // the code only; never the keys
	}
	expires, err := time.Parse(time.RFC3339, body.Expiration) // when they stop working
	if err != nil {                                           // unreadable time
		return credentials{}, fmt.Errorf("imds credentials: expiration: %w", err) // refuse keys with unknown lifetime
	}

	c.cached = credentials{ // keep them for later calls
		accessKeyID:  body.AccessKeyId,     // public half
		secretKey:    body.SecretAccessKey, // private half
		sessionToken: body.Token,           // session token
		expires:      expires,              // expiry
	}
	return c.cached, nil // the fresh keys
}

// call makes one metadata request and returns the body. With token empty it asks
// for a new session token; otherwise it sends the token.
func (c *credSource) call(ctx context.Context, method, path, token string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, nil) // the request
	if err != nil {                                                       // bad URL
		return "", err // pass it up
	}
	if token == "" { // asking for a token
		req.Header.Set("X-aws-ec2-metadata-token-ttl-seconds", imdsTokenTTL) // its lifetime
	} else { // asking for metadata
		req.Header.Set("X-aws-ec2-metadata-token", token) // prove this is an IMDSv2 session
	}

	resp, err := c.client.Do(req) // send it
	if err != nil {               // network failure or timeout
		return "", err // pass it up
	}
	defer resp.Body.Close() // always close the body

	b, err := io.ReadAll(io.LimitReader(resp.Body, imdsMaxBody)) // read at most 64 KB
	if err != nil {                                              // cut off mid-answer
		return "", err // pass it up
	}
	if resp.StatusCode != http.StatusOK { // 401, 404 and so on
		return "", fmt.Errorf("status %d", resp.StatusCode) // the status only, not the body
	}
	return string(b), nil // the answer
}
