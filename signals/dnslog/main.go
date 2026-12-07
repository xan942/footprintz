// footprintz-dnslog: answers "which resolvers looked up this token?" for the
// signals API, over a Unix socket. It reads Route 53's query log from CloudWatch
// Logs while anyone is asking, and keeps what it finds in memory for a few minutes.
// Nothing about tokens, resolvers or subnets is written to disk or to the journal.
package main // a Go program that builds to one binary

import (
	"context"       // shutdown signal for the poller and server
	"encoding/json" // writes the JSON answer
	"errors"        // recognising a normal server shutdown
	"log"           // start-up and error messages, to the systemd journal
	"net"           // the Unix socket
	"net/http"      // HTTP over the socket
	"os"            // removing a stale socket, setting its permissions
	"os/signal"     // stopping cleanly on SIGTERM
	"syscall"       // the SIGTERM value
	"time"          // timeouts
)

const (
	socketPath = "/run/footprintz-dnslog/dnslog.sock" // in the RuntimeDirectory systemd creates
	socketMode = 0o660                                // owner and group (the API's supplementary group) only
	lookupPath = "/lookup"                            // the one route
)

// main starts the poller and serves the socket until SIGTERM or SIGINT.
func main() {
	log.SetFlags(0) // no timestamps: the journal adds its own

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt) // cancelled on stop
	defer stop()                                                                           // release the signal handler

	asns := &asnSource{path: ip2asnPath} // resolver address → ASN table
	go asns.watch()                      // load it now, reload when the daily download changes it

	s := newStore(asns.lookup) // tokens being asked about, named with the table
	p := &poller{              // the log reader
		store:    s,                                                    // shares the store
		creds:    newCredSource(),                                      // keys from IMDSv2
		endpoint: logsEndpoint,                                         // CloudWatch Logs in us-east-1
		client:   &http.Client{Transport: &http.Transport{Proxy: nil}}, // direct: no proxy sees signed requests
		now:      time.Now,                                             // the real clock
	}
	go p.run(ctx) // polls only while someone is asking

	ln, err := listen(socketPath) // the socket
	if err != nil {               // can't serve without it
		log.Fatalf("listen: %v", err) // exit; systemd restarts it
	}

	server := &http.Server{ // HTTP over the socket, with limits
		Handler:           newMux(s, time.Now), // the route below
		ReadHeaderTimeout: 2 * time.Second,     // the API sends a tiny request at once
		ReadTimeout:       2 * time.Second,     // whole request
		WriteTimeout:      2 * time.Second,     // whole answer
		IdleTimeout:       30 * time.Second,    // close idle kept-alive connections
		MaxHeaderBytes:    4 << 10,             // 4 KB of headers at most
	}
	go func() { // stop serving when the signal arrives
		<-ctx.Done()                                                                // wait for it
		shutCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second) // let open requests finish
		defer cancel()                                                              // free the timer
		server.Shutdown(shutCtx)                                                    // stop accepting, then close
	}()

	log.Printf("listening on %s", socketPath)                                         // one line at start-up
	if err := server.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) { // serve until shut down
		log.Fatalf("serve: %v", err) // a real failure
	}
}

// listen creates the Unix socket at path, replacing a stale one left by a crash,
// and limits it to owner and group.
func listen(path string) (net.Listener, error) {
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) { // a leftover socket blocks Listen
		return nil, err // something else is in the way
	}
	ln, err := net.Listen("unix", path) // create and bind the socket
	if err != nil {                     // failed
		return nil, err // pass it up
	}
	if err := os.Chmod(path, socketMode); err != nil { // owner and group only
		ln.Close()      // don't serve with the wrong permissions
		return nil, err // pass it up
	}
	return ln, nil // ready
}

// newMux builds the route; tests call it too.
func newMux(s *store, now func() time.Time) *http.ServeMux {
	mux := http.NewServeMux()                                                        // Go's standard router
	mux.HandleFunc("GET "+lookupPath, func(w http.ResponseWriter, r *http.Request) { // GET /lookup?t=TOKEN
		w.Header().Set("Content-Type", "application/json") // the body is JSON
		w.Header().Set("Cache-Control", "no-store")        // every answer is about one token

		token := r.URL.Query().Get("t") // the token
		if !validToken(token) {         // not 32 lowercase hex characters
			writeError(w, http.StatusBadRequest, "bad token") // refuse
			return                                            // done
		}
		st, ok := s.ask(token, now()) // register the question, get what's known
		if !ok {                      // too many tokens tracked
			writeError(w, http.StatusServiceUnavailable, "busy") // try later
			return                                               // done
		}
		if err := json.NewEncoder(w).Encode(st); err != nil { // write the answer
			log.Printf("writing answer: %v", err) // the caller went away; no token logged
		}
	})
	return mux // any other path gets 404, other methods 405
}

// writeError sends a JSON error body with the given status. (http.Error would
// replace the JSON content type with text/plain.)
func writeError(w http.ResponseWriter, code int, msg string) {
	w.WriteHeader(code)                                        // the status
	json.NewEncoder(w).Encode(map[string]string{"error": msg}) // {"error":"..."}
}
