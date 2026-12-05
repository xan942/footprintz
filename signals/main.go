// Footprintz signals API: answers GET /signals/v1 with what the network side of a
// visit reveals. It listens on loopback only; nginx on the same server forwards
// /signals/ to it after checking CloudFront's secret header. Nothing is stored or
// logged per request: each answer is built from that request's headers and forgotten.
package main // a Go program that builds to one binary

import (
	"encoding/json" // writes the JSON answer
	"log"           // start-up and error messages, to the systemd journal
	"net/http"      // the web server
	"time"          // timeouts
)

const (
	listenAddr  = "127.0.0.1:8081" // loopback only: unreachable from outside the server
	signalsPath = "/signals/v1"    // the one route; CloudFront sends /signals/* here via nginx
)

// answer is the JSON body returned to the page; it gains the network fields later.
type answer struct {
	Status string `json:"status"` // "ok" while the service is a skeleton
}

// main sets up the routes and serves until the process is stopped.
func main() {
	log.SetFlags(0) // no timestamps: the journal adds its own

	server := &http.Server{ // the web server and its limits
		Addr:              listenAddr,       // where it listens
		Handler:           newMux(),         // the routes below
		ReadHeaderTimeout: 5 * time.Second,  // drop a client that sends headers too slowly
		ReadTimeout:       5 * time.Second,  // whole request must arrive within 5 s
		WriteTimeout:      5 * time.Second,  // answer must be sent within 5 s
		IdleTimeout:       60 * time.Second, // close an idle kept-alive connection after 60 s
		MaxHeaderBytes:    16 << 10,         // 16 KB of headers at most
	}

	log.Printf("listening on %s", listenAddr) // one line at start-up
	log.Fatal(server.ListenAndServe())        // serve; only returns on failure, which is logged
}

// newMux builds the routes; tests call it too, so they exercise the same routing.
func newMux() *http.ServeMux {
	mux := http.NewServeMux()                         // Go's standard router
	mux.HandleFunc("GET "+signalsPath, handleSignals) // GET (and HEAD) on the one path; other methods get 405
	return mux                                        // any other path gets 404 from the router
}

// handleSignals writes the answer for one request.
func handleSignals(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")  // the body is JSON
	w.Header().Set("Cache-Control", "no-store")         // every answer is about one visitor: never cache it
	w.Header().Set("X-Content-Type-Options", "nosniff") // browsers must treat it as JSON, nothing else

	if err := json.NewEncoder(w).Encode(answer{Status: "ok"}); err != nil { // write the JSON body
		log.Printf("writing answer: %v", err) // the visitor went away mid-answer; no request details logged
	}
}
