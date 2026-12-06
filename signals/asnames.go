package main // same program as main.go

import (
	"bufio"        // reads the list line by line
	"errors"       // error values for a rejected list
	"fmt"          // error messages with numbers in them
	"io"           // the reader the list comes from
	"log"          // load results and errors, to the systemd journal
	"os"           // opens and checks the list file
	"sort"         // sorts entries and searches them
	"strconv"      // turns the ASN text into a number
	"strings"      // splitting and trimming lines
	"sync/atomic"  // swaps in a new table without locking requests out
	"time"         // how often the file is checked
	"unicode"      // spots control characters in names
	"unicode/utf8" // checks names are valid UTF-8
)

const (
	asnFile       = "/var/lib/footprintz-lists/asn.txt" // written by the footprintz-lists service
	asnCheckEvery = time.Minute                         // how often the file's size and time are compared
	asnMinEntries = 50000                               // fewer usable lines than this means a broken download
	asnMaxName    = 100                                 // longer names are cut to this many bytes
)

// asnTable maps AS numbers to display names. Names are stored end to end in one
// string, so the whole list takes a few MB instead of one allocation per name.
type asnTable struct {
	asns []uint32 // AS numbers, sorted ascending
	ends []uint32 // ends[i] is where the name of asns[i] stops in blob
	blob string   // every name, back to back
}

// asNames holds the table in use; nil until a list has loaded.
var asNames atomic.Pointer[asnTable]

// name returns the display name for asn, or nil when the table has none.
func (t *asnTable) name(asn uint32) *string {
	if t == nil { // no list loaded
		return nil
	}
	i := sort.Search(len(t.asns), func(i int) bool { return t.asns[i] >= asn }) // binary search for asn
	if i == len(t.asns) || t.asns[i] != asn {                                   // not in the list
		return nil
	}
	start := uint32(0) // the first name starts at 0
	if i > 0 {         // later names start where the previous one ended
		start = t.ends[i-1]
	}
	s := t.blob[start:t.ends[i]] // this entry's name
	return &s
}

// asnEntry is one parsed line: its number and where its name sits in the parse buffer.
type asnEntry struct {
	asn        uint32 // AS number
	start, end uint32 // the name's position in the parse buffer
}

// parseASNames reads lines of the form "21928 T-MOBILE-AS21928 - T-Mobile USA, Inc., US".
// Malformed lines are skipped; the list is rejected if too few usable lines remain.
// Names are copied into one buffer as they're read, so no line is kept on its own
// and a reload stays small next to the table already in use.
func parseASNames(r io.Reader) (*asnTable, error) {
	var entries []asnEntry    // usable lines
	var raw strings.Builder   // every name, in file order
	skipped := 0              // malformed lines
	sc := bufio.NewScanner(r) // line reader
	sc.Buffer(nil, 4096)      // a line longer than 4 KB is an error, not a memory spike
	for sc.Scan() {           // each line
		asn, name, ok := parseASNLine(sc.Text()) // number and cleaned name
		if !ok {                                 // malformed
			skipped++
			continue
		}
		start := uint32(raw.Len())                                         // where this name begins
		raw.WriteString(name)                                              // copy it into the buffer
		entries = append(entries, asnEntry{asn, start, uint32(raw.Len())}) // remember its number and position
	}
	if err := sc.Err(); err != nil { // read error or an overlong line
		return nil, fmt.Errorf("reading list: %w", err)
	}
	if len(entries) < asnMinEntries { // a truncated or wrong file
		return nil, fmt.Errorf("only %d usable lines (%d skipped), want at least %d", len(entries), skipped, asnMinEntries)
	}

	sort.SliceStable(entries, func(i, j int) bool { return entries[i].asn < entries[j].asn }) // sort by number for searching; repeats keep their file order
	names := raw.String()                                                                     // the buffer as one string
	t := &asnTable{asns: make([]uint32, 0, len(entries)), ends: make([]uint32, 0, len(entries))}
	var b strings.Builder // the names again, now in number order
	b.Grow(len(names))    // one allocation for all of them
	for i, e := range entries {
		if i > 0 && e.asn == entries[i-1].asn { // a repeated number: keep the one earlier in the file
			continue
		}
		b.WriteString(names[e.start:e.end])      // append the name
		t.asns = append(t.asns, e.asn)           // its number
		t.ends = append(t.ends, uint32(b.Len())) // where it ends
	}
	t.blob = b.String() // freeze the names
	return t, nil
}

// parseASNLine splits one line into its number and display name.
func parseASNLine(line string) (uint32, string, bool) {
	numText, rest, ok := strings.Cut(line, " ")                           // "21928" and "T-MOBILE-AS21928 - T-Mobile USA, Inc., US"
	if !ok || numText == "" || len(numText) > 10 || !allDigits(numText) { // number missing or not 1–10 digits
		return 0, "", false
	}
	n, err := strconv.ParseUint(numText, 10, 32) // decimal, must fit in 32 bits
	if err != nil || n == 0 {                    // too large, or AS0
		return 0, "", false
	}
	name := cleanASName(rest) // "T-Mobile USA, Inc."
	if name == "" {           // nothing usable left
		return 0, "", false
	}
	return uint32(n), name, true
}

// cleanASName turns "HANDLE - Organisation, CC" or "HANDLE Organisation, CC" into
// "Organisation". With no organisation, the handle is used. Returns "" if the text
// isn't valid UTF-8 or holds control characters.
func cleanASName(rest string) string {
	if !utf8.ValidString(rest) || strings.IndexFunc(rest, unicode.IsControl) >= 0 { // broken or unsafe text
		return ""
	}
	if i := len(rest) - 4; i > 0 && rest[i:i+2] == ", " && isUpperLetter(rune(rest[i+2])) && isUpperLetter(rune(rest[i+3])) {
		rest = rest[:i] // drop the trailing ", US" country code
	}
	handle, org, _ := strings.Cut(rest, " ") // the handle is the first word
	org = strings.TrimPrefix(org, "- ")      // the " - " separator, when present
	org = strings.TrimSpace(org)             // stray spaces
	if org == "" {                           // no organisation: show the handle
		org = handle
	}
	if len(org) > asnMaxName { // cap the length, cutting on a character boundary
		cut := asnMaxName
		for cut > 0 && !utf8.RuneStart(org[cut]) { // step back to the start of a character
			cut--
		}
		org = strings.TrimSpace(org[:cut])
	}
	return org
}

// loadASNames reads the list file and installs it. A missing or rejected file
// leaves the current table in place.
func loadASNames() {
	f, err := os.Open(asnFile) // open read-only
	if err != nil {
		if errors.Is(err, os.ErrNotExist) { // not downloaded yet
			log.Printf("asn names: %s not found; names stay null", asnFile)
		} else {
			log.Printf("asn names: %v", err)
		}
		return
	}
	defer f.Close() // close when done

	t, err := parseASNames(f) // parse and check
	if err != nil {           // keep the last good table
		log.Printf("asn names: rejected %s: %v; keeping the previous list", asnFile, err)
		return
	}
	asNames.Store(t)                                        // swap it in; requests in flight keep the old one
	log.Printf("asn names: loaded %d entries", len(t.asns)) // one line per load
}

// watchASNames checks the list file every minute and loads it when it first appears
// or its size or modification time changes. It runs for the life of the process.
func watchASNames() {
	lastSize := int64(-1) // -1: nothing checked yet
	var lastMod time.Time // modification time at the last load attempt
	for {
		fi, err := os.Stat(asnFile) // size and time, without reading the file
		switch {
		case err != nil && lastSize == -1: // missing on the first check
			loadASNames() // logs that it's missing, once
			lastSize = -2 // checked, but nothing loaded
		case err == nil && (fi.Size() != lastSize || !fi.ModTime().Equal(lastMod)): // appeared or changed
			lastSize, lastMod = fi.Size(), fi.ModTime() // remember it, so a rejected file isn't retried every minute
			loadASNames()
		}
		time.Sleep(asnCheckEvery) // wait before checking again
	}
}
