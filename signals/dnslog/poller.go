// The query log reader: parses Route 53 query log lines, keeps what each asked-for
// token's lookups revealed, and polls CloudWatch Logs only while someone is waiting.
package main // part of the footprintz-dnslog program

import (
	"bytes"         // the request body
	"context"       // stops the poller and caps each call
	"encoding/json" // FilterLogEvents speaks JSON
	"fmt"           // error messages
	"io"            // reading response bodies
	"log"           // errors, to the systemd journal
	"net/http"      // talking to CloudWatch Logs
	"net/netip"     // resolver addresses as compact values
	"sort"          // orders ASNs by how many resolvers they cover
	"strings"       // splitting log lines
	"sync"          // the store is shared by the poller and the socket server
	"time"          // polling intervals and expiry
)

const (
	logGroup     = "/aws/route53/dns.footprintz.fyi"       // where Route 53 writes the zone's queries
	logsRegion   = "us-east-1"                             // Route 53 query logs live only here
	logsEndpoint = "https://logs.us-east-1.amazonaws.com/" // CloudWatch Logs API in that region
	zoneSuffix   = ".dns.footprintz.fyi"                   // every token is looked up as <token> + this

	pollEvery   = 5 * time.Second  // time between log reads while someone is waiting
	idleAfter   = 2 * time.Minute  // stop polling this long after the last question
	lookback    = 3 * time.Minute  // each read covers queries from this far back (log delay seen: up to ~51 s)
	maxPages    = 20               // at most this many result pages per read
	tokenTTL    = 5 * time.Minute  // forget a token this long after it was first asked about
	noneAfter   = 90 * time.Second // no lookup seen by then: answer "none"
	maxTokens   = 10000            // most tokens tracked at once; bounds memory
	maxASNs     = 4                // most distinct resolver ASNs in one answer
	logsMaxBody = 16 << 20         // 16 MB: cap on one FilterLogEvents response
	logsTimeout = 10 * time.Second // one FilterLogEvents call must finish in this time
)

// lookup is what the store knows about one token.
type lookup struct {
	asked     time.Time               // when it was first asked about
	resolvers map[netip.Addr]struct{} // distinct resolver addresses that looked it up; memory only
	subnet    bool                    // true if any of those lookups carried an EDNS client subnet
}

// status is the answer for one token. It never carries an address or a subnet.
type status struct {
	Status    string   `json:"status"`         // "waiting", "found" or "none"
	Resolvers int      `json:"resolvers"`      // how many distinct resolver addresses looked it up
	Subnet    bool     `json:"subnet"`         // whether any of them passed on part of the visitor's address
	ASNs      []uint32 `json:"asns,omitempty"` // the networks those resolvers belong to, most resolvers first; 0 = not in the table
}

// store holds the tokens being asked about. The socket server and the poller share it.
type store struct {
	mu         sync.Mutex              // guards everything below
	tokens     map[string]*lookup      // by token
	lastDemand time.Time               // when anyone last asked
	wake       chan struct{}           // nudges an idle poller; holds at most one nudge
	asnOf      func(netip.Addr) uint32 // resolver address → ASN (0 if unknown); nil leaves ASNs out
}

// newStore returns an empty store that names resolvers with asnOf (which may be nil).
func newStore(asnOf func(netip.Addr) uint32) *store {
	return &store{
		asnOf:  asnOf,                    // address → ASN
		tokens: make(map[string]*lookup), // no tokens yet
		wake:   make(chan struct{}, 1),   // room for one pending nudge
	}
}

// validToken reports whether t is exactly 32 lowercase hex characters.
func validToken(t string) bool {
	if len(t) != 32 { // 16 random bytes, hex-encoded
		return false // wrong length
	}
	for i := 0; i < len(t); i++ { // each character
		c := t[i]                                            // one byte
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') { // not lowercase hex
			return false // reject
		}
	}
	return true // all hex
}

// ask registers a question about token (already validated) and returns what is known.
// ok is false when the store is full and the token is new.
func (s *store) ask(token string, now time.Time) (st status, ok bool) {
	s.mu.Lock()         // exclusive access
	defer s.mu.Unlock() // released on return

	l := s.tokens[token] // known already?
	if l == nil {        // first question about it
		if len(s.tokens) >= maxTokens { // full
			return status{}, false // the caller answers "busy"
		}
		l = &lookup{asked: now, resolvers: make(map[netip.Addr]struct{})} // start tracking it
		s.tokens[token] = l                                               // keep it
	}

	s.lastDemand = now // someone is waiting
	select {           // nudge the poller without blocking
	case s.wake <- struct{}{}: // delivered
	default: // a nudge is already pending
	}

	switch { // what to answer
	case len(l.resolvers) > 0: // at least one lookup seen
		return status{Status: "found", Resolvers: len(l.resolvers), Subnet: l.subnet, ASNs: s.rankASNs(l)}, true // count, flag and networks; never addresses
	case now.Sub(l.asked) > noneAfter: // waited long enough
		return status{Status: "none"}, true // the lookup never reached Route 53
	default: // still within the log delay
		return status{Status: "waiting"}, true // ask again later
	}
}

// rankASNs returns the distinct ASNs of a token's resolvers, the ASN covering the
// most resolver addresses first (ties: lower number first), at most maxASNs.
func (s *store) rankASNs(l *lookup) []uint32 {
	if s.asnOf == nil { // no table configured
		return nil // leave ASNs out
	}
	count := make(map[uint32]int) // resolver addresses per ASN
	for a := range l.resolvers {  // each distinct address
		count[s.asnOf(a)]++ // its network (0 if unknown)
	}
	asns := make([]uint32, 0, len(count)) // the distinct ASNs
	for asn := range count {              // collect them
		asns = append(asns, asn) // add one
	}
	sort.Slice(asns, func(i, j int) bool { // most resolvers first
		if count[asns[i]] != count[asns[j]] { // different counts
			return count[asns[i]] > count[asns[j]] // larger count first
		}
		return asns[i] < asns[j] // tie: lower ASN first, so answers are stable
	})
	if len(asns) > maxASNs { // too many to show
		asns = asns[:maxASNs] // keep the top ones
	}
	return asns // ranked list
}

// record adds the log lines of one read to the tokens being tracked. Lines for
// tokens nobody asked about are ignored.
func (s *store) record(lines []string) {
	s.mu.Lock()                  // exclusive access
	defer s.mu.Unlock()          // released on return
	for _, line := range lines { // each log line
		token, resolver, subnet, ok := parseLine(line) // pick out the parts used
		if !ok {                                       // not a token lookup
			continue // skip it
		}
		l := s.tokens[token] // is anyone asking about it?
		if l == nil {        // no
			continue // skip it
		}
		l.resolvers[resolver] = struct{}{} // add the address (a set: repeats count once)
		l.subnet = l.subnet || subnet      // any line with a subnet sets the flag
	}
}

// expire forgets tokens first asked about more than tokenTTL ago.
func (s *store) expire(now time.Time) {
	s.mu.Lock()                      // exclusive access
	defer s.mu.Unlock()              // released on return
	for token, l := range s.tokens { // each token
		if now.Sub(l.asked) > tokenTTL { // too old
			delete(s.tokens, token) // forget it, addresses included
		}
	}
}

// active reports whether anyone asked within idleAfter.
func (s *store) active(now time.Time) bool {
	s.mu.Lock()                              // exclusive access
	defer s.mu.Unlock()                      // released on return
	return now.Sub(s.lastDemand) < idleAfter // recent demand
}

// parseLine reads one Route 53 query log line:
// version time zone-id name type rcode protocol edge resolver-ip client-subnet
// It returns the token, the resolver address and whether a client subnet was sent.
func parseLine(line string) (token string, resolver netip.Addr, subnet bool, ok bool) {
	f := strings.Fields(line) // split on spaces
	if len(f) != 10 {         // not a query line (e.g. Route 53's test event)
		return "", netip.Addr{}, false, false // skip
	}
	name := strings.TrimSuffix(strings.ToLower(f[3]), ".") // resolvers may randomise letter case; drop a trailing dot
	label, found := strings.CutSuffix(name, zoneSuffix)    // what comes before .dns.footprintz.fyi
	if !found || !validToken(label) {                      // the zone itself, or a name that isn't one token
		return "", netip.Addr{}, false, false // skip
	}
	addr, err := netip.ParseAddr(f[8]) // the resolver's address
	if err != nil {                    // malformed
		return "", netip.Addr{}, false, false // skip
	}
	return label, addr.Unmap(), f[9] != "-", true // "-" means no client subnet was sent
}

// credGetter is anything that returns AWS credentials (credSource, or a stub in tests).
type credGetter interface {
	get(ctx context.Context, now time.Time) (credentials, error)
}

// poller reads the query log into the store while anyone is waiting.
type poller struct {
	store    *store           // where results go
	creds    credGetter       // AWS keys
	endpoint string           // CloudWatch Logs URL; tests point it at a fake server
	client   *http.Client     // HTTP client for the Logs API
	now      func() time.Time // the clock; tests replace it
}

// run polls until ctx is cancelled, sleeping on the wake channel while idle.
func (p *poller) run(ctx context.Context) {
	for { // forever
		if !p.store.active(p.now()) { // nobody waiting
			select {
			case <-p.store.wake: // someone asked: start polling
			case <-ctx.Done(): // shutting down
				return // stop
			}
		}
		if err := p.pollOnce(ctx); err != nil { // one read
			log.Printf("poll: %v", err) // the error only; no tokens or addresses
		}
		p.store.expire(p.now()) // drop old tokens
		select {
		case <-time.After(pollEvery): // wait before the next read
		case <-ctx.Done(): // shutting down
			return // stop
		}
	}
}

// filterRequest is the FilterLogEvents request body.
type filterRequest struct {
	LogGroupName string `json:"logGroupName"`        // which log group
	StartTime    int64  `json:"startTime"`           // earliest query time, ms since 1970
	EndTime      int64  `json:"endTime"`             // latest query time, ms since 1970
	NextToken    string `json:"nextToken,omitempty"` // continues a previous page
}

// filterResponse is the part of the FilterLogEvents answer that is used.
type filterResponse struct {
	Events []struct {
		Message string `json:"message"` // one log line
	} `json:"events"` // lines on this page
	NextToken string `json:"nextToken"` // set when more pages follow
}

// pollOnce reads every log line from the last lookback window and records them.
func (p *poller) pollOnce(ctx context.Context) error {
	now := p.now()                      // one clock reading for the whole read
	creds, err := p.creds.get(ctx, now) // current keys
	if err != nil {                     // no keys
		return err // pass it up
	}
	req := filterRequest{ // the time window
		LogGroupName: logGroup,                       // the query log
		StartTime:    now.Add(-lookback).UnixMilli(), // from 3 minutes ago
		EndTime:      now.UnixMilli(),                // to now
	}
	var lines []string                       // every line read
	for page := 0; page < maxPages; page++ { // page by page, up to the cap
		resp, err := p.filter(ctx, req, creds, now) // one call
		if err != nil {                             // failed
			return err // pass it up; nothing recorded from a partial read
		}
		for _, e := range resp.Events { // each line on the page
			lines = append(lines, e.Message) // keep it
		}
		if resp.NextToken == "" { // last page
			break // done
		}
		req.NextToken = resp.NextToken // ask for the next page
	}
	p.store.record(lines) // match lines to tokens
	return nil            // success
}

// filter makes one signed FilterLogEvents call.
func (p *poller) filter(ctx context.Context, body filterRequest, creds credentials, now time.Time) (filterResponse, error) {
	payload, err := json.Marshal(body) // the JSON body
	if err != nil {                    // can't happen with these field types
		return filterResponse{}, err // pass it up
	}
	ctx, cancel := context.WithTimeout(ctx, logsTimeout) // cap this call
	defer cancel()                                       // free the timer

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.endpoint, bytes.NewReader(payload)) // the request
	if err != nil {                                                                                    // bad URL
		return filterResponse{}, err // pass it up
	}
	req.Header.Set("Content-Type", "application/x-amz-json-1.1")    // the Logs API's JSON flavour
	req.Header.Set("X-Amz-Target", "Logs_20140328.FilterLogEvents") // which API action
	signRequest(req, payload, creds, logsRegion, "logs", now)       // SigV4 signature

	resp, err := p.client.Do(req) // send it
	if err != nil {               // network failure or timeout
		return filterResponse{}, err // pass it up
	}
	defer resp.Body.Close() // always close the body

	b, err := io.ReadAll(io.LimitReader(resp.Body, logsMaxBody)) // read at most 16 MB
	if err != nil {                                              // cut off mid-answer
		return filterResponse{}, err // pass it up
	}
	if resp.StatusCode != http.StatusOK { // an AWS error
		var e struct {
			Type string `json:"__type"` // e.g. AccessDeniedException
		}
		json.Unmarshal(b, &e)                                                              // best effort; Type stays empty if it fails
		return filterResponse{}, fmt.Errorf("logs: status %d %s", resp.StatusCode, e.Type) // status and error type only
	}
	var out filterResponse                          // the parsed answer
	if err := json.Unmarshal(b, &out); err != nil { // parse it
		return filterResponse{}, fmt.Errorf("logs: %w", err) // not the expected JSON
	}
	return out, nil // the page
}
