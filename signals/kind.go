package main // same program as main.go

import (
	"bufio"         // reads the hosting list line by line
	"encoding/json" // reads Tor's relay list
	"fmt"           // error messages with numbers in them
	"io"            // the readers lists come from
	"net/netip"     // parses and compares IP addresses
	"sort"          // sorts and searches ASNs
	"strconv"       // turns ASN text into numbers
	"strings"       // splitting lines
)

const (
	hostingMinEntries = 1000     // fewer usable lines than this means a broken download
	torMinRelays      = 500      // fewer exit relays than this means a broken download
	torMaxBytes       = 20 << 20 // stop reading the relay list after 20 MB
)

// asnSet is a sorted list of AS numbers, searched by binary search.
type asnSet struct {
	asns []uint32 // sorted ascending, no repeats
}

// contains reports whether asn is in the set; a nil set contains nothing.
func (s *asnSet) contains(asn uint32) bool {
	if s == nil { // no list loaded
		return false
	}
	i := sort.Search(len(s.asns), func(i int) bool { return s.asns[i] >= asn }) // binary search
	return i < len(s.asns) && s.asns[i] == asn                                  // found exactly
}

// parseHostingASNs reads bgp.tools tag CSV lines such as `AS16276,OVH SAS` and keeps
// the numbers. Malformed lines are skipped; too few usable lines rejects the list.
func parseHostingASNs(r io.Reader) (*asnSet, error) {
	var asns []uint32         // usable numbers
	skipped := 0              // malformed lines
	sc := bufio.NewScanner(r) // line reader
	sc.Buffer(nil, 4096)      // a line longer than 4 KB is an error, not a memory spike
	for sc.Scan() {           // each line
		field, _, _ := strings.Cut(sc.Text(), ",")                // "AS16276"
		num, ok := strings.CutPrefix(field, "AS")                 // "16276"
		if !ok || num == "" || len(num) > 10 || !allDigits(num) { // not AS + 1–10 digits
			skipped++
			continue
		}
		n, err := strconv.ParseUint(num, 10, 32) // decimal, must fit in 32 bits
		if err != nil || n == 0 {                // too large, or AS0
			skipped++
			continue
		}
		asns = append(asns, uint32(n)) // keep it
	}
	if err := sc.Err(); err != nil { // read error or an overlong line
		return nil, fmt.Errorf("reading list: %w", err)
	}
	if len(asns) < hostingMinEntries { // a truncated or wrong file
		return nil, fmt.Errorf("only %d usable lines (%d skipped), want at least %d", len(asns), skipped, hostingMinEntries)
	}
	sort.Slice(asns, func(i, j int) bool { return asns[i] < asns[j] }) // sort for searching
	out := asns[:1]                                                    // first number
	for _, n := range asns[1:] {                                       // drop repeats
		if n != out[len(out)-1] {
			out = append(out, n)
		}
	}
	return &asnSet{asns: out}, nil
}

// addrSet is a set of IP addresses, stored in their plain form (IPv4 never as ::ffff:…),
// plus the /64 blocks of its IPv6 addresses.
type addrSet struct {
	addrs map[netip.Addr]struct{} // the addresses
	nets6 map[[8]byte]struct{}    // first 64 bits of each IPv6 address
}

// contains reports whether addr is in the set, or is IPv6 in the same /64 as an
// address in it; a nil set contains nothing.
func (s *addrSet) contains(addr netip.Addr) bool {
	if s == nil { // no list loaded
		return false
	}
	addr = addr.Unmap()             // compare in plain form
	if _, ok := s.addrs[addr]; ok { // listed exactly
		return true
	}
	if addr.Is6() { // IPv6: a relay usually sends exit traffic from another address in its own /64
		_, ok := s.nets6[prefix64(addr)]
		return ok
	}
	return false
}

// add puts addr in the set, and its /64 too when it's IPv6.
func (s *addrSet) add(addr netip.Addr) {
	addr = addr.Unmap()        // plain form
	s.addrs[addr] = struct{}{} // the address itself
	if addr.Is6() {            // IPv6
		s.nets6[prefix64(addr)] = struct{}{} // its /64 block
	}
}

// prefix64 returns the first 64 bits of an IPv6 address (its /64 block).
func prefix64(addr netip.Addr) [8]byte {
	b := addr.As16()  // all 16 bytes
	var p [8]byte     // the first 8
	copy(p[:], b[:8]) // copy them
	return p
}

// onionooDetails is the part of Tor's Onionoo "details" document that is used;
// any other field is ignored.
type onionooDetails struct {
	Relays []struct {
		OrAddresses   []string `json:"or_addresses"`   // "ip:port" or "[ipv6]:port" the relay listens on
		ExitAddresses []string `json:"exit_addresses"` // IPv4 addresses its exit traffic was seen leaving from
	} `json:"relays"`
}

// parseTorExits reads an Onionoo details document for exit relays and collects every
// exit address plus each relay's own addresses. Tor lists no IPv6 exit addresses, and
// a relay may send IPv6 exit traffic from any address in its /64 (e.g. listening on
// [2a0b:f4c2:1::186], exiting from 2a0b:f4c2:1::1), so IPv6 is matched by /64.
func parseTorExits(r io.Reader) (*addrSet, error) {
	var doc onionooDetails                                                               // decoded document
	if err := json.NewDecoder(io.LimitReader(r, torMaxBytes)).Decode(&doc); err != nil { // malformed, or cut off at 20 MB
		return nil, fmt.Errorf("decoding relay list: %w", err)
	}
	if len(doc.Relays) < torMinRelays { // a truncated or wrong file
		return nil, fmt.Errorf("only %d relays, want at least %d", len(doc.Relays), torMinRelays)
	}
	set := &addrSet{addrs: make(map[netip.Addr]struct{}, 3*len(doc.Relays)), nets6: make(map[[8]byte]struct{}, len(doc.Relays))} // room for about three addresses and one /64 each
	for _, relay := range doc.Relays {
		for _, a := range relay.ExitAddresses { // plain addresses
			if addr, err := netip.ParseAddr(a); err == nil && addr.Zone() == "" {
				set.add(addr)
			}
		}
		for _, a := range relay.OrAddresses { // "ip:port" or "[ipv6]:port"
			if ap, err := netip.ParseAddrPort(a); err == nil && ap.Addr().Zone() == "" {
				set.add(ap.Addr())
			}
		}
	}
	return set, nil
}

// lookups are the lists one request is answered from; any of them may be nil.
type lookups struct {
	names   *asnTable // ASN → display name
	hosting *asnSet   // hosting and cloud ASNs
	tor     *addrSet  // Tor exit addresses
}

// currentLookups takes the lists in use right now, once per request.
func currentLookups() lookups {
	return lookups{names: asNames.cur.Load(), hosting: hostingASNs.cur.Load(), tor: torExits.cur.Load()}
}

// networkKind returns "tor", "hosting" or "isp", or nil when it can't be told.
// "isp" needs both lists loaded and a viewer address, so a missing list never
// mislabels a Tor exit or a cloud server as an ordinary ISP.
func networkKind(addr netip.Addr, haveAddr bool, asn uint32, lk lookups) *string {
	kind := ""
	switch {
	case haveAddr && lk.tor.contains(addr): // the address is a Tor exit
		kind = "tor"
	case lk.hosting.contains(asn): // the network is a hosting or cloud provider
		kind = "hosting"
	case haveAddr && lk.tor != nil && lk.hosting != nil: // both lists checked, neither matched
		kind = "isp"
	default: // not enough to say
		return nil
	}
	return &kind
}
