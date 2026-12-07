package main // same program as main.go

import (
	"context"       // the timeout on each helper request
	"encoding/json" // reads the helper's answer, writes this one
	"errors"        // unwraps client errors
	"fmt"           // error text for unexpected statuses
	"io"            // caps the helper's answer
	"log"           // helper failures, to the systemd journal
	"net"           // dials the Unix socket
	"net/http"      // the route and the client
	"net/url"       // strips the request URL (with its token) from errors
	"sync/atomic"   // rate-limits failure log lines
	"time"          // timeouts
)

const (
	dnsPath       = "/signals/v1/dns"                    // the route; CloudFront sends /signals/* here via nginx
	dnslogSocket  = "/run/footprintz-dnslog/dnslog.sock" // the footprintz-dnslog helper
	helperTimeout = 2 * time.Second                      // one question to the helper must finish in this time
	helperMaxBody = 4 << 10                              // 4 KB: far more than any helper answer
	maxResolvers  = 4                                    // most resolvers in one answer (the helper sends at most 4)
	failureLogGap = time.Minute                          // at most one "helper unavailable" line per minute
)

// dnsAnswer is the JSON body for /signals/v1/dns. It never carries an address or a subnet.
type dnsAnswer struct {
	Status    string     `json:"status"`    // waiting, found, none or unavailable
	Resolvers []resolver `json:"resolvers"` // the networks that looked up the name; empty unless found
	Subnet    bool       `json:"subnet"`    // whether any of them passed on part of the visitor's address
}

// helperAnswer is the part of the helper's JSON that is used.
type helperAnswer struct {
	Status string   `json:"status"` // waiting, found or none
	Subnet bool     `json:"subnet"` // client subnet seen
	ASNs   []uint32 `json:"asns"`   // resolver networks, most resolvers first
}

// dnsHandler answers /signals/v1/dns by asking the helper over its socket.
type dnsHandler struct {
	client  *http.Client // dials the helper's socket whatever the URL says
	base    string       // URL prefix for the helper; the host part is ignored
	lastLog atomic.Int64 // when a failure was last logged (Unix seconds)
}

// newDNSHandler returns a handler that talks to the helper at socket.
func newDNSHandler(socket string) *dnsHandler {
	return &dnsHandler{
		client: &http.Client{
			Transport: &http.Transport{ // a transport that never opens a network connection
				DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) { // host and port ignored
					return (&net.Dialer{}).DialContext(ctx, "unix", socket) // always the socket
				},
				MaxIdleConns: 4, // keep a few connections open between polls
			},
			Timeout: helperTimeout, // whole request, including reading the answer
		},
		base: "http://dnslog", // any host; the dialer ignores it
	}
}

// tokenOK reports whether t is exactly 32 lowercase hex characters.
func tokenOK(t string) bool {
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

// ServeHTTP answers one poll from the page.
func (d *dnsHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")  // the body is JSON
	w.Header().Set("Cache-Control", "no-store")         // every answer is about one visitor: never cache it
	w.Header().Set("X-Content-Type-Options", "nosniff") // browsers must treat it as JSON, nothing else

	token := r.URL.Query().Get("t") // the page's random token
	if !tokenOK(token) {            // not 32 lowercase hex characters
		writeDNS(w, http.StatusBadRequest, dnsAnswer{Status: "bad token", Resolvers: []resolver{}}) // refuse
		return                                                                                      // done
	}

	h, err := d.ask(r.Context(), token) // ask the helper
	if err != nil {                     // down, slow, busy or nonsense
		d.logFailure(err)                                                                                     // at most once a minute, never with the token
		writeDNS(w, http.StatusServiceUnavailable, dnsAnswer{Status: "unavailable", Resolvers: []resolver{}}) // the page shows "couldn't check"
		return                                                                                                // done
	}

	var viewer uint32                                          // the visitor's ASN; 0 if unknown
	if n := readNetwork(r.Header.Get(hdrASN), nil); n != nil { // CloudFront's header, checked as for /signals/v1
		viewer = n.ASN // use it
	}
	names := asNames.cur.Load()                                                   // the RIPE list in use now (may be nil)
	out := dnsAnswer{Status: h.Status, Subnet: h.Subnet, Resolvers: []resolver{}} // empty list rather than null
	if h.Status == "found" {                                                      // only a found answer has resolvers
		for i, asn := range h.ASNs { // each network, in the helper's order
			if i == maxResolvers { // cap, in case the helper ever sends more
				break // stop
			}
			out.Resolvers = append(out.Resolvers, nameResolver(asn, viewer, names)) // named and classified
		}
	}
	writeDNS(w, http.StatusOK, out) // send it
}

// ask sends one question to the helper and checks its answer.
func (d *dnsHandler) ask(ctx context.Context, token string) (helperAnswer, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, d.base+"/lookup?t="+token, nil) // the token is already checked
	if err != nil {                                                                             // can't happen with a checked token
		return helperAnswer{}, err // pass it up
	}
	resp, err := d.client.Do(req) // over the socket
	if err != nil {               // helper not running, or too slow
		var ue *url.Error        // client errors repeat the URL, token included
		if errors.As(err, &ue) { // that kind of error
			err = ue.Err // keep only the cause
		}
		return helperAnswer{}, err // pass it up
	}
	defer resp.Body.Close() // always close the body

	if resp.StatusCode != http.StatusOK { // 503 busy, or anything unexpected
		return helperAnswer{}, fmt.Errorf("helper status %d", resp.StatusCode) // the status only
	}
	var h helperAnswer                                                                           // the parsed answer
	if err := json.NewDecoder(io.LimitReader(resp.Body, helperMaxBody)).Decode(&h); err != nil { // at most 4 KB
		return helperAnswer{}, fmt.Errorf("helper answer: %w", err) // not the expected JSON
	}
	switch h.Status { // only the three known states
	case "waiting", "found", "none": // fine
		return h, nil // use it
	}
	return helperAnswer{}, errors.New("helper answer: unknown status") // anything else is treated as a failure
}

// logFailure logs a helper failure, at most once per failureLogGap.
func (d *dnsHandler) logFailure(err error) {
	now := time.Now().Unix()                         // seconds
	last := d.lastLog.Load()                         // the previous line's time
	if now-last < int64(failureLogGap/time.Second) { // logged recently
		return // stay quiet
	}
	if d.lastLog.CompareAndSwap(last, now) { // only one request logs
		log.Printf("dns: helper unavailable: %v", err) // the cause only; no token, no address
	}
}

// writeDNS writes an answer with the given status.
func writeDNS(w http.ResponseWriter, code int, a dnsAnswer) {
	w.WriteHeader(code)                                  // the status
	if err := json.NewEncoder(w).Encode(a); err != nil { // the body
		log.Printf("writing answer: %v", err) // the visitor went away mid-answer; no request details logged
	}
}
