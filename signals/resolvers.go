package main // same program as main.go

// publicResolvers names the networks that run well-known public DNS resolvers.
// ASNs checked against iptoasn's table: the networks announcing each service's
// resolver addresses.
var publicResolvers = map[uint32]string{
	13335:  "Cloudflare", // 1.1.1.1
	15169:  "Google",     // 8.8.8.8
	19281:  "Quad9",      // 9.9.9.9
	36692:  "OpenDNS",    // 208.67.222.222 (Cisco)
	212772: "AdGuard",    // 94.140.14.14
	34939:  "NextDNS",    // 45.90.28.0
	398962: "Control D",  // 76.76.2.0
	57138:  "Mullvad",    // 194.242.2.2
}

// resolver is one network that looked up the visitor's test name.
type resolver struct {
	ASN  uint32  `json:"asn"`  // AS number; 0 when the address wasn't in the table
	Name *string `json:"name"` // display name, or null
	Kind string  `json:"kind"` // provider, public, other or unknown
}

// nameResolver names asn and says how it relates to the visitor: "provider" when it
// is the visitor's own network, "public" for a known public resolver, "unknown" for
// ASN 0, "other" for anything else. viewerASN is 0 when the visitor's is unknown.
func nameResolver(asn, viewerASN uint32, names *asnTable) resolver {
	r := resolver{ASN: asn, Kind: "other"} // the default
	if asn == 0 {                          // address not in the table
		r.Kind = "unknown" // nothing more to say
		return r           // no name
	}
	if public, ok := publicResolvers[asn]; ok { // a known public resolver
		r.Name = &public // its short name
		r.Kind = "public"
	} else { // anything else
		r.Name = names.name(asn) // the RIPE name, or null
	}
	if asn == viewerASN { // the visitor's own network runs it
		r.Kind = "provider" // takes precedence over "public"
	}
	return r // named and classified
}
