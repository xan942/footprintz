package main // same program as main.go

import (
	"errors"      // tells a missing file apart from other errors
	"io"          // the reader a list is parsed from
	"log"         // load results and errors, to the systemd journal
	"os"          // opens and checks list files
	"sync/atomic" // swaps in a new list without locking requests out
	"time"        // how often files are checked
)

const (
	listDir        = "/var/lib/footprintz-lists" // written by the footprintz-lists service, readable by the API
	listCheckEvery = time.Minute                 // how often each file's size and time are compared
)

// list is one downloaded file the API reads: where it lives, how to parse it, and
// the parsed copy in use (nil until a file has loaded).
type list[T any] struct {
	label string                      // name used in log lines
	path  string                      // the file
	parse func(io.Reader) (*T, error) // turns the file into T, or rejects it
	size  func(*T) int                // entry count, for the log line
	cur   atomic.Pointer[T]           // the parsed copy requests use
}

// The three lists. Each is nil-safe: a list that hasn't loaded gives no answer.
var (
	asNames = &list[asnTable]{label: "asn names", path: listDir + "/asn.txt",
		parse: parseASNames, size: func(t *asnTable) int { return len(t.asns) }} // ASN → display name
	hostingASNs = &list[asnSet]{label: "hosting asns", path: listDir + "/hosting.csv",
		parse: parseHostingASNs, size: func(s *asnSet) int { return len(s.asns) }} // ASNs of hosting and cloud networks
	torExits = &list[addrSet]{label: "tor exits", path: listDir + "/tor.json",
		parse: parseTorExits, size: func(s *addrSet) int { return len(s.addrs) }} // Tor exit addresses
)

// load reads the file and installs it. A missing or rejected file leaves the
// current copy in place.
func (l *list[T]) load() {
	f, err := os.Open(l.path) // open read-only
	if err != nil {
		if errors.Is(err, os.ErrNotExist) { // not downloaded yet
			log.Printf("%s: %s not found; leaving it out", l.label, l.path)
		} else {
			log.Printf("%s: %v", l.label, err)
		}
		return
	}
	defer f.Close() // close when done

	v, err := l.parse(f) // parse and check
	if err != nil {      // keep the last good copy
		log.Printf("%s: rejected %s: %v; keeping the previous copy", l.label, l.path, err)
		return
	}
	l.cur.Store(v)                                          // swap it in; requests in flight keep the old one
	log.Printf("%s: loaded %d entries", l.label, l.size(v)) // one line per load
}

// watch checks the file every minute and loads it when it first appears or its
// size or modification time changes. It runs for the life of the process.
func (l *list[T]) watch() {
	lastSize := int64(-1) // -1: nothing checked yet
	var lastMod time.Time // modification time at the last load attempt
	for {
		fi, err := os.Stat(l.path) // size and time, without reading the file
		switch {
		case err != nil && lastSize == -1: // missing on the first check
			l.load()      // logs that it's missing, once
			lastSize = -2 // checked, but nothing loaded
		case err == nil && (fi.Size() != lastSize || !fi.ModTime().Equal(lastMod)): // appeared or changed
			lastSize, lastMod = fi.Size(), fi.ModTime() // remember it, so a rejected file isn't retried every minute
			l.load()
		}
		time.Sleep(listCheckEvery) // wait before checking again
	}
}
