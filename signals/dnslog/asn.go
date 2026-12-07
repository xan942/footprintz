// Resolver address → ASN, from iptoasn's ip2asn-combined table (public domain),
// downloaded daily by footprintz-lists. Neighbouring ranges with the same ASN are
// merged, and each address family is kept as one sorted slice for binary search.
package main // part of the footprintz-dnslog program

import (
	"bufio"         // reads the table line by line
	"compress/gzip" // the file stays compressed on disk
	"errors"        // tells a missing file apart from other errors
	"fmt"           // error messages
	"io"            // the reader the table is parsed from
	"log"           // load results, to the systemd journal
	"net/netip"     // parsing and comparing addresses
	"os"            // opens and checks the file
	"sort"          // binary search
	"strconv"       // parsing ASNs
	"strings"       // splitting lines
	"sync/atomic"   // swaps in a new table without locking lookups out
	"time"          // how often the file is checked
)

const (
	ip2asnPath     = "/var/lib/footprintz-lists/ip2asn.tsv.gz" // written by footprintz-lists
	ip2asnMinLines = 300000                                    // a shorter file is treated as broken (the full one has ~719,000)
	asnCheckEvery  = time.Minute                               // how often the file's size and time are compared
)

// range4 is an IPv4 range and its ASN; addresses as 32-bit numbers.
type range4 struct {
	start, end uint32 // first and last address
	asn        uint32 // the network announcing it
}

// range6 is an IPv6 range and its ASN; addresses as two 64-bit halves.
type range6 struct {
	start, end [2]uint64 // first and last address (high half, low half)
	asn        uint32    // the network announcing it
}

// asnTable is one loaded copy of the table.
type asnTable struct {
	v4 []range4 // IPv4 ranges, sorted, not overlapping
	v6 []range6 // IPv6 ranges, sorted, not overlapping
}

// halves splits an IPv6 address into two 64-bit numbers, high half first.
func halves(a netip.Addr) [2]uint64 {
	b := a.As16()            // 16 bytes
	var h [2]uint64          // the result
	for i := 0; i < 8; i++ { // each byte of each half
		h[0] = h[0]<<8 | uint64(b[i])   // high half
		h[1] = h[1]<<8 | uint64(b[i+8]) // low half
	}
	return h // high, low
}

// less6 reports whether a comes before b.
func less6(a, b [2]uint64) bool {
	return a[0] < b[0] || a[0] == b[0] && a[1] < b[1] // compare high halves, then low
}

// next6 returns a + 1 (wrapping at the top of the address space).
func next6(a [2]uint64) [2]uint64 {
	a[1]++         // add one to the low half
	if a[1] == 0 { // it overflowed
		a[0]++ // carry into the high half
	}
	return a // the next address
}

// parseIP2ASN reads the gzip table. It rejects the file if it has fewer than
// minLines lines, if over 1% of lines are malformed, or if ranges are out of order.
func parseIP2ASN(r io.Reader, minLines int) (*asnTable, error) {
	zr, err := gzip.NewReader(r) // unpack while reading
	if err != nil {              // not gzip
		return nil, err // reject
	}
	defer zr.Close() // release the decompressor

	t := &asnTable{}                        // the table being built
	lines, bad := 0, 0                      // counts, for the 1% rule
	sc := bufio.NewScanner(zr)              // one line at a time
	sc.Buffer(make([]byte, 64<<10), 64<<10) // lines up to 64 KB
	for sc.Scan() {                         // each line
		lines++                                 // count it
		f := strings.SplitN(sc.Text(), "\t", 4) // start, end, ASN, rest (country and name, unused)
		if len(f) < 4 {                         // too few fields
			bad++    // malformed
			continue // next line
		}
		start, err1 := netip.ParseAddr(f[0])                                                          // first address
		end, err2 := netip.ParseAddr(f[1])                                                            // last address
		asn, err3 := strconv.ParseUint(f[2], 10, 32)                                                  // the ASN
		if err1 != nil || err2 != nil || err3 != nil || start.Is4() != end.Is4() || end.Less(start) { // unreadable or inconsistent
			bad++    // malformed
			continue // next line
		}
		if asn == 0 { // "Not routed": no network to name
			continue // skip, but it was a good line
		}
		if start.Is4() { // IPv4
			s, e := start.As4(), end.As4()                                                    // 4 bytes each
			r := range4{uint32(s[0])<<24 | uint32(s[1])<<16 | uint32(s[2])<<8 | uint32(s[3]), // as a number
				uint32(e[0])<<24 | uint32(e[1])<<16 | uint32(e[2])<<8 | uint32(e[3]), uint32(asn)} // end and ASN
			if n := len(t.v4); n > 0 { // compare with the previous range
				p := &t.v4[n-1]       // previous
				if r.start <= p.end { // overlaps or goes backwards
					return nil, fmt.Errorf("line %d: IPv4 ranges out of order", lines) // reject the whole file
				}
				if p.asn == r.asn && p.end+1 == r.start { // same network, directly after
					p.end = r.end // extend it instead of adding a range
					continue      // next line
				}
			}
			t.v4 = append(t.v4, r) // a new range
		} else { // IPv6
			r := range6{halves(start), halves(end), uint32(asn)} // as numbers
			if n := len(t.v6); n > 0 {                           // compare with the previous range
				p := &t.v6[n-1]             // previous
				if !less6(p.end, r.start) { // overlaps or goes backwards
					return nil, fmt.Errorf("line %d: IPv6 ranges out of order", lines) // reject the whole file
				}
				if p.asn == r.asn && next6(p.end) == r.start { // same network, directly after
					p.end = r.end // extend it instead of adding a range
					continue      // next line
				}
			}
			t.v6 = append(t.v6, r) // a new range
		}
	}
	if err := sc.Err(); err != nil { // cut off, damaged, or a line over 64 KB
		return nil, err // reject
	}
	if lines < minLines { // far too short
		return nil, fmt.Errorf("%d lines, expected at least %d", lines, minLines) // reject
	}
	if bad*100 > lines { // over 1% malformed
		return nil, fmt.Errorf("%d of %d lines malformed", bad, lines) // reject
	}
	t.v4 = append([]range4(nil), t.v4...) // copy to an exact-size slice, freeing the growth headroom
	t.v6 = append([]range6(nil), t.v6...) // same for IPv6
	return t, nil                         // ready
}

// lookup returns the ASN announcing a, or 0 if the table has none.
func (t *asnTable) lookup(a netip.Addr) uint32 {
	if t == nil { // not loaded yet
		return 0 // unknown
	}
	a = a.Unmap() // an IPv4 address written as IPv6 is treated as IPv4
	if a.Is4() {  // IPv4
		b := a.As4()                                                              // 4 bytes
		n := uint32(b[0])<<24 | uint32(b[1])<<16 | uint32(b[2])<<8 | uint32(b[3]) // as a number
		i := sort.Search(len(t.v4), func(i int) bool { return t.v4[i].end >= n }) // first range ending at or after it
		if i < len(t.v4) && t.v4[i].start <= n {                                  // and starting at or before it
			return t.v4[i].asn // found
		}
		return 0 // in a gap
	}
	h := halves(a)                                                                  // as numbers
	i := sort.Search(len(t.v6), func(i int) bool { return !less6(t.v6[i].end, h) }) // first range ending at or after it
	if i < len(t.v6) && !less6(h, t.v6[i].start) {                                  // and starting at or before it
		return t.v6[i].asn // found
	}
	return 0 // in a gap
}

// asnSource holds the current table and reloads it when the file changes.
type asnSource struct {
	path string                   // the file
	cur  atomic.Pointer[asnTable] // the copy lookups use; nil until loaded
}

// lookup returns the ASN for a from the current table (0 if none is loaded).
func (s *asnSource) lookup(a netip.Addr) uint32 {
	return s.cur.Load().lookup(a) // nil-safe
}

// load reads and installs the file. A missing or rejected file keeps the current copy.
func (s *asnSource) load() {
	f, err := os.Open(s.path) // open read-only
	if err != nil {           // can't open it
		if errors.Is(err, os.ErrNotExist) { // not downloaded yet
			log.Printf("ip2asn: %s not found; resolvers stay unnamed", s.path) // say so once
		} else { // anything else
			log.Printf("ip2asn: %v", err) // the error
		}
		return // keep what's loaded
	}
	defer f.Close() // close when done

	t, err := parseIP2ASN(f, ip2asnMinLines) // parse and check
	if err != nil {                          // rejected
		log.Printf("ip2asn: rejected %s: %v; keeping the previous copy", s.path, err) // say why
		return                                                                        // keep what's loaded
	}
	s.cur.Store(t)                                                                // swap it in; lookups in progress keep the old one
	log.Printf("ip2asn: loaded %d IPv4 and %d IPv6 ranges", len(t.v4), len(t.v6)) // one line per load
}

// watch checks the file every minute and loads it when it first appears or its
// size or modification time changes. It runs for the life of the process.
func (s *asnSource) watch() {
	lastSize := int64(-1) // -1: nothing checked yet
	var lastMod time.Time // modification time at the last load attempt
	for {                 // forever
		fi, err := os.Stat(s.path) // size and time, without reading the file
		switch {
		case err != nil && lastSize == -1: // missing on the first check
			s.load()      // logs that it's missing, once
			lastSize = -2 // checked, but nothing loaded
		case err == nil && (fi.Size() != lastSize || !fi.ModTime().Equal(lastMod)): // appeared or changed
			lastSize, lastMod = fi.Size(), fi.ModTime() // remember it, so a rejected file isn't retried every minute
			s.load()                                    // read it
		}
		time.Sleep(asnCheckEvery) // wait before checking again
	}
}
