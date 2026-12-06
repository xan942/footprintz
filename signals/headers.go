package main // same program as main.go

import (
	"net/http"     // the request's headers
	"net/netip"    // parses IP addresses without DNS or allocation surprises
	"strconv"      // turns the ASN text into a number
	"strings"      // splitting and trimming header values
	"unicode"      // letter and digit checks for the city name
	"unicode/utf8" // checks the city name is valid UTF-8
)

// Headers CloudFront adds to each request it forwards to the origin.
const (
	hdrAddress = "CloudFront-Viewer-Address"        // viewer IP and source port, e.g. 198.51.100.10:46532
	hdrASN     = "CloudFront-Viewer-ASN"            // the viewer network's AS number, digits only
	hdrCountry = "CloudFront-Viewer-Country"        // two-letter country code, e.g. US
	hdrRegion  = "CloudFront-Viewer-Country-Region" // region code within the country, e.g. CA
	hdrCity    = "CloudFront-Viewer-City"           // city name, free text
	hdrPostal  = "CloudFront-Viewer-Postal-Code"    // postal code, e.g. 94103
	hdrTLS     = "CloudFront-Viewer-TLS"            // version:cipher:handshake, e.g. TLSv1.3:TLS_AES_128_GCM_SHA256:fullHandshake
	hdrHTTP    = "CloudFront-Viewer-Http-Version"   // 1.0, 1.1, 2.0 or 3.0
)

// network is the viewer's network. Name comes from the ASN list; Kind from the Tor and
// hosting lists.
type network struct {
	ASN  uint32  `json:"asn"`  // AS number, always present when this object is
	Name *string `json:"name"` // display name of the network, or null
	Kind *string `json:"kind"` // isp, hosting or tor, or null
}

// location is CloudFront's IP-based location guess; each field is null when missing or malformed.
type location struct {
	Country *string `json:"country"` // two-letter country code
	Region  *string `json:"region"`  // region code
	City    *string `json:"city"`    // city name
	Postal  *string `json:"postal"`  // postal code
}

// tlsInfo is the TLS version and cipher of the viewer's connection to CloudFront.
type tlsInfo struct {
	Version *string `json:"version"` // e.g. TLSv1.3
	Cipher  *string `json:"cipher"`  // e.g. TLS_AES_128_GCM_SHA256
}

// tlsVersions are the only version strings accepted from the TLS header.
var tlsVersions = map[string]bool{"TLSv1": true, "TLSv1.1": true, "TLSv1.2": true, "TLSv1.3": true}

// httpVersions are the only values accepted from the HTTP version header.
var httpVersions = map[string]bool{"1.0": true, "1.1": true, "2.0": true, "3.0": true}

// readHeaders builds the answer from one request's headers and the lists in lk (any
// of which may be nil). Anything missing or malformed becomes null; it never fails.
// The viewer's address lives only in this call: it sets the IP version and the Tor
// check, and is never stored or logged.
func readHeaders(h http.Header, lk lookups) answer {
	addr, haveAddr := readAddress(h.Get(hdrAddress)) // the viewer's IP, without the port
	a := answer{
		IPVersion: ipVersion(addr, haveAddr),            // 4 or 6
		Network:   readNetwork(h.Get(hdrASN), lk.names), // AS number and its name
		Location:  readLocation(h),                      // country, region, city, postal code
		TLS:       readTLS(h.Get(hdrTLS)),               // version and cipher
		HTTP:      pick(h.Get(hdrHTTP), httpVersions),   // HTTP version if it's a known one
	}
	if a.Network != nil { // a network to classify
		a.Network.Kind = networkKind(addr, haveAddr, a.Network.ASN, lk) // tor, hosting or isp
	}
	return a
}

// readAddress returns the IP from a valid "address:port" value.
func readAddress(v string) (netip.Addr, bool) {
	v = strings.TrimSpace(v)    // ignore stray spaces around the value
	if v == "" || len(v) > 64 { // missing, or far longer than any address plus port
		return netip.Addr{}, false
	}
	addr, ok := parseAddress(v) // the IP without the port
	return addr.Unmap(), ok     // IPv4 written in IPv6 form becomes plain IPv4
}

// ipVersion returns 4 or 6 for a valid address, or nil.
func ipVersion(addr netip.Addr, ok bool) *int {
	if !ok { // no usable address
		return nil
	}
	version := 6    // assume IPv6
	if addr.Is4() { // plain IPv4
		version = 4
	}
	return &version
}

// parseAddress takes the IP out of "ip:port" (IPv4 or IPv6, with or without brackets).
// If there is no port, the whole value is tried as an IP.
func parseAddress(v string) (netip.Addr, bool) {
	if i := strings.LastIndexByte(v, ':'); i > 0 { // the port follows the last colon
		host := strings.Trim(v[:i], "[]")                                        // drop brackets around an IPv6 address
		if addr, err := netip.ParseAddr(host); err == nil && addr.Zone() == "" { // valid IP, no interface suffix
			return addr, true
		}
	}
	addr, err := netip.ParseAddr(v)              // no port: try the value as it is
	return addr, err == nil && addr.Zone() == "" // valid only without an interface suffix
}

// readNetwork returns the network for an ASN made of 1–10 digits, with its name
// from names when listed, or nil.
func readNetwork(v string, names *asnTable) *network {
	v = strings.TrimSpace(v)                     // ignore stray spaces
	if v == "" || len(v) > 10 || !allDigits(v) { // AS numbers are at most 10 digits (32-bit)
		return nil
	}
	n, err := strconv.ParseUint(v, 10, 32) // decimal, must fit in 32 bits
	if err != nil || n == 0 {              // too large, or AS0 (reserved, never a real network)
		return nil
	}
	return &network{ASN: uint32(n), Name: names.name(uint32(n))} // name is null when unlisted; kind is left null
}

// readLocation returns the location guess, or nil when none of its parts is usable.
func readLocation(h http.Header) *location {
	loc := location{
		Country: check(h.Get(hdrCountry), 2, 2, isUpperLetter), // exactly two capital letters
		Region:  check(h.Get(hdrRegion), 1, 3, isUpperOrDigit), // 1–3 capitals or digits
		City:    checkCity(h.Get(hdrCity)),                     // letters, spaces and common punctuation
		Postal:  check(h.Get(hdrPostal), 1, 12, isPostalChar),  // up to 12 letters, digits, spaces or hyphens
	}
	if loc.Country == nil && loc.Region == nil && loc.City == nil && loc.Postal == nil { // nothing usable
		return nil
	}
	return &loc
}

// readTLS splits "version:cipher:handshake" and checks each part, or returns nil.
func readTLS(v string) *tlsInfo {
	v = strings.TrimSpace(v)     // ignore stray spaces
	if v == "" || len(v) > 128 { // missing, or longer than any real value
		return nil
	}
	parts := strings.Split(v, ":")                        // version, cipher, handshake type
	info := tlsInfo{Version: pick(parts[0], tlsVersions)} // version only if it's a known one
	if len(parts) > 1 {                                   // a cipher part exists
		info.Cipher = check(parts[1], 1, 64, isCipherChar) // OpenSSL/IANA cipher names: letters, digits, _ and -
	}
	if info.Version == nil && info.Cipher == nil { // neither part usable
		return nil
	}
	return &info
}

// pick returns v if it's one of the allowed values, or nil.
func pick(v string, allowed map[string]bool) *string {
	v = strings.TrimSpace(v) // ignore stray spaces
	if !allowed[v] {         // not on the list
		return nil
	}
	return &v
}

// check returns v if its length is within min..max bytes and every character passes ok, or nil.
func check(v string, min, max int, ok func(rune) bool) *string {
	v = strings.TrimSpace(v)          // ignore stray spaces
	if len(v) < min || len(v) > max { // too short or too long
		return nil
	}
	for _, r := range v { // every character
		if !ok(r) { // one bad character rejects the whole value
			return nil
		}
	}
	return &v
}

// checkCity accepts up to 64 bytes of valid UTF-8 made of letters, accents, digits,
// spaces and the punctuation found in place names.
func checkCity(v string) *string {
	if !utf8.ValidString(v) { // broken encoding
		return nil
	}
	return check(v, 1, 64, func(r rune) bool {
		return unicode.IsLetter(r) || unicode.IsMark(r) || unicode.IsDigit(r) || // letters, accents, digits
			strings.ContainsRune(" -.'()", r) // space and place-name punctuation
	})
}

// allDigits reports whether every byte of v is 0–9.
func allDigits(v string) bool {
	for i := 0; i < len(v); i++ { // each byte
		if v[i] < '0' || v[i] > '9' { // not a digit
			return false
		}
	}
	return true
}

// Character tests for check().
func isUpperLetter(r rune) bool  { return r >= 'A' && r <= 'Z' }                       // A–Z
func isUpperOrDigit(r rune) bool { return isUpperLetter(r) || (r >= '0' && r <= '9') } // A–Z or 0–9
func isPostalChar(r rune) bool { // letters, digits, space, hyphen
	return isUpperOrDigit(r) || (r >= 'a' && r <= 'z') || r == ' ' || r == '-'
}
func isCipherChar(r rune) bool { // letters, digits, underscore, hyphen
	return (isPostalChar(r) && r != ' ') || r == '_'
}
