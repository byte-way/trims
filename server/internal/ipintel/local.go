package ipintel

import (
	"net"
	"os"
	"strconv"
	"strings"

	"github.com/oschwald/geoip2-golang"
	"go.uber.org/zap"
)

// cgnatNet is RFC 6598 carrier-grade NAT space. Not covered by IP.IsPrivate(),
// but equally pointless to send to a reputation source.
var cgnatNet = &net.IPNet{IP: net.IPv4(100, 64, 0, 0), Mask: net.CIDRMask(10, 32)}

// isPublicIP reports whether an address is a routable public IP worth classifying.
// It parses the address instead of comparing string prefixes: a prefix such as
// "172.2" also matches the public range 172.2.x.x, and prefix lists miss CGNAT,
// link-local and most IPv6 forms.
func isPublicIP(ip string) bool {
	s := strings.TrimSpace(ip)
	if s == "" || s == "localhost" {
		return false
	}
	s = strings.Trim(s, "[]")
	if i := strings.Index(s, "%"); i >= 0 { // zone suffix, e.g. fe80::1%eth0
		s = s[:i]
	}
	parsed := net.ParseIP(s)
	if parsed == nil {
		return false
	}
	if parsed.IsLoopback() || parsed.IsPrivate() || parsed.IsLinkLocalUnicast() ||
		parsed.IsLinkLocalMulticast() || parsed.IsMulticast() ||
		parsed.IsUnspecified() || parsed.IsInterfaceLocalMulticast() {
		return false
	}
	if v4 := parsed.To4(); v4 != nil && cgnatNet.Contains(v4) {
		return false
	}
	return true
}

// Local MMDB readers
//
// Two optional databases, both read with the maxminddb reader already compiled
// into this binary for GeoIP:
//
//   IPINTEL_ASN_MMDB_PATH: GeoLite2-ASN. Free. Identifies the network owner,
//                            which combined with a hosting-ASN list classifies
//                            datacenter/hosting traffic locally at ~microsecond
//                            cost and with no rate limit.
//   IPINTEL_ANON_MMDB_PATH: GeoIP2-Anonymous-IP. Paid. Authoritative for
//                            VPN/proxy/Tor/hosting, and the only local source
//                            that can prove an address is clean.
//
// Both are memory-mapped and read-only, so lookups are safe from many
// goroutines and cost nothing per call beyond the lookup itself.

type localDB struct {
	asn         *geoip2.Reader
	anon        *geoip2.Reader
	hostingASNs map[uint]bool

	// Plain-text CIDR datasets, the free route to fully-local classification.
	// See cidrset.go; the reference lists are X4BNet/lists_vpn (MIT).
	vpnNets *cidrSet
	dcNets  *cidrSet
	torNets *cidrSet
	// When true, a public address absent from every loaded local dataset is
	// reported clean rather than unknown. That is what lets coverage reach ~100%
	// with no external lookups at all.
	//
	// It is opt-in because it is a judgement about the dataset, not a fact: any
	// positive-only list can miss a VPN, so declaring absence to mean "clean" is
	// only true once the operator has loaded a list they consider comprehensive.
	// (MaxMind's Anonymous IP database is also just a list; the difference is
	// coverage, not epistemology.)
	treatAbsenceAsClean bool
}

func openLocalDB(log *zap.Logger) *localDB {
	l := &localDB{hostingASNs: defaultHostingASNs()}

	// CIDR datasets first: they are the cheapest to consult and the only local
	// source available without a paid subscription.
	for _, spec := range []struct {
		env  string
		dest **cidrSet
		what string
	}{
		{"IPINTEL_VPN_CIDR_FILE", &l.vpnNets, "VPN"},
		{"IPINTEL_DATACENTER_CIDR_FILE", &l.dcNets, "datacenter"},
		{"IPINTEL_TOR_CIDR_FILE", &l.torNets, "Tor exit"},
	} {
		p := strings.TrimSpace(os.Getenv(spec.env))
		if p == "" {
			continue
		}
		set, err := loadCIDRSet(p)
		if err != nil {
			log.Error("ipintel: failed to load CIDR list",
				zap.String("kind", spec.what), zap.String("path", p), zap.Error(err))
			continue
		}
		*spec.dest = set
		log.Info("ipintel: local CIDR list loaded",
			zap.String("kind", spec.what), zap.String("path", p), zap.Int("networks", set.Len()))
	}
	l.treatAbsenceAsClean = boolEnv("IPINTEL_LOCAL_AUTHORITATIVE", false)

	if p := strings.TrimSpace(os.Getenv("IPINTEL_ASN_MMDB_PATH")); p != "" {
		if r, err := geoip2.Open(p); err != nil {
			log.Error("ipintel: failed to open ASN database; hosting detection degraded",
				zap.String("path", p), zap.Error(err))
		} else {
			l.asn = r
			log.Info("ipintel: local ASN database loaded", zap.String("path", p))
		}
	}
	if p := strings.TrimSpace(os.Getenv("IPINTEL_ANON_MMDB_PATH")); p != "" {
		if r, err := geoip2.Open(p); err != nil {
			log.Error("ipintel: failed to open anonymous-IP database",
				zap.String("path", p), zap.Error(err))
		} else {
			l.anon = r
			log.Info("ipintel: local anonymous-IP database loaded", zap.String("path", p))
		}
	}

	// Operators can extend the hosting list without a rebuild.
	for _, tok := range strings.FieldsFunc(os.Getenv("IPINTEL_EXTRA_HOSTING_ASNS"), func(r rune) bool {
		return r == ',' || r == ' ' || r == ';'
	}) {
		tok = strings.TrimPrefix(strings.TrimSpace(strings.ToLower(tok)), "as")
		if n, err := strconv.ParseUint(tok, 10, 32); err == nil {
			l.hostingASNs[uint(n)] = true
		}
	}
	return l
}

func (l *localDB) close() {
	if l == nil {
		return
	}
	if l.asn != nil {
		_ = l.asn.Close()
	}
	if l.anon != nil {
		_ = l.anon.Close()
	}
}

// authoritative returns true when this local data can conclude "clean", which is
// what allows full coverage with no external lookups.
//
// Two ways to get there:
//   - the paid anonymous-IP database, which is authoritative by construction; or
//   - CIDR datasets the operator has explicitly declared comprehensive via
//     IPINTEL_LOCAL_AUTHORITATIVE.
//
// An ASN database alone never qualifies: absence of an ASN from a hosting list is
// no evidence that a residential VPN isn't running there.
func (l *localDB) authoritative() bool {
	if l == nil {
		return false
	}
	if l.anon != nil {
		return true
	}
	return l.treatAbsenceAsClean && (l.vpnNets.loaded() || l.dcNets.loaded())
}

func (l *localDB) available() bool {
	return l != nil && (l.anon != nil || l.asn != nil ||
		l.vpnNets.loaded() || l.dcNets.loaded() || l.torNets.loaded())
}

// datasetSummary reports what local data is loaded, for startup logs and the
// admin diagnostics endpoint.
func (l *localDB) datasetSummary() map[string]any {
	if l == nil {
		return map[string]any{}
	}
	return map[string]any{
		"anon_db":          l.anon != nil,
		"asn_db":           l.asn != nil,
		"vpn_networks":     l.vpnNets.Len(),
		"dc_networks":      l.dcNets.Len(),
		"tor_networks":     l.torNets.Len(),
		"absence_is_clean": l.treatAbsenceAsClean,
		"authoritative":    l.authoritative(),
	}
}

// lookup classifies from local data only. ok=false means "no local opinion":
// distinct from a confident "clean".
func (l *localDB) lookup(ip net.IP) (Verdict, bool) {
	if l == nil || ip == nil {
		return Verdict{}, false
	}

	v := Verdict{Status: StatusUnknown}

	// ASN first: cheap, and enriches whatever verdict we end up with.
	if l.asn != nil {
		if rec, err := l.asn.ASN(ip); err == nil && rec != nil {
			v.ASN = rec.AutonomousSystemNumber
			v.ASNOrg = rec.AutonomousSystemOrganization
		}
	}

	if l.anon != nil {
		rec, err := l.anon.AnonymousIP(ip)
		if err == nil && rec != nil {
			v.Source = SourceLocalAnon
			v.IsHosting = rec.IsHostingProvider
			v.IsProxy = rec.IsPublicProxy || rec.IsAnonymousVPN
			switch {
			case rec.IsTorExitNode:
				v.Status = StatusTor
			case rec.IsAnonymousVPN:
				v.Status = StatusVPN
			case rec.IsPublicProxy:
				v.Status = StatusProxy
			case rec.IsHostingProvider:
				v.Status = StatusHosting
			default:
				// Authoritative negative: this database knows about anonymizers,
				// and this address isn't in it.
				v.Status = StatusClean
			}
			return v, true
		}
	}

	// CIDR datasets, in descending order of specificity. Tor and explicit VPN
	// membership outrank a generic datacenter range, since the datacenter list is
	// a superset that also covers plain cloud hosting.
	switch {
	case l.torNets.contains(ip):
		v.Status = StatusTor
		v.IsProxy = true
		v.Source = SourceLocalCIDR
		return v, true
	case l.vpnNets.contains(ip):
		v.Status = StatusVPN
		v.IsProxy = true
		v.Source = SourceLocalCIDR
		return v, true
	case l.dcNets.contains(ip):
		v.Status = StatusHosting
		v.IsHosting = true
		v.Source = SourceLocalCIDR
		return v, true
	}

	// An ASN on the hosting list is still a positive we can stand behind.
	if v.ASN != 0 {
		if p := matchVPNProvider(v.ASNOrg, ""); p != "" {
			v.Status = StatusVPN
			v.IsProxy = true
			v.Source = SourceLocalASN
			return v, true
		}
		if l.hostingASNs[v.ASN] {
			v.Status = StatusHosting
			v.IsHosting = true
			v.Source = SourceLocalASN
			return v, true
		}
	}

	// Nothing matched. Only call that clean if the operator has declared the
	// loaded datasets comprehensive; otherwise report no opinion, because
	// "absent from a positive-only list" is not evidence of anything.
	if l.treatAbsenceAsClean && (l.vpnNets.loaded() || l.dcNets.loaded()) {
		v.Status = StatusClean
		v.Source = SourceLocalCIDR
		return v, true
	}

	return v, false
}

// defaultHostingASNs is a conservative set of large hosting/cloud networks.
// Traffic from these is non-residential by definition. Small and
// high-confidence: a bloated guess-list would misclassify carrier traffic, and
// operators can extend it via IPINTEL_EXTRA_HOSTING_ASNS.
func defaultHostingASNs() map[uint]bool {
	return map[uint]bool{
		16509:  true, // Amazon AWS
		14618:  true, // Amazon AES
		15169:  true, // Google
		396982: true, // Google Cloud
		8075:   true, // Microsoft
		8068:   true, // Microsoft Azure
		13335:  true, // Cloudflare
		14061:  true, // DigitalOcean
		16276:  true, // OVH
		24940:  true, // Hetzner
		20473:  true, // Vultr / Choopa
		63949:  true, // Akamai / Linode
		36351:  true, // SoftLayer / IBM
		45102:  true, // Alibaba Cloud
		37963:  true, // Alibaba
		132203: true, // Tencent
		9009:   true, // M247 (widely used by VPN exits)
		60068:  true, // Datacamp / CDN77
		212238: true, // Datacamp
		51167:  true, // Contabo
		197540: true, // netcup
		62240:  true, // Clouvider
		30633:  true, // Leaseweb
		29073:  true, // Quasi Networks
	}
}

// knownVPNProviders are matched against ISP/Org/ASN-org text. Matching is on
// token boundaries: a bare "vpn" substring test flagged any operator whose name
// merely contained those three letters.
var knownVPNProviders = []string{
	"expressvpn", "nordvpn", "surfshark", "protonvpn", "mullvad",
	"private internet access", "cyberghost", "ivpn", "windscribe",
	"torguard", "ipvanish", "hotspot shield", "tunnelbear",
	"hide.me", "vpn", "tor exit", "tor relay",
}

// matchVPNProvider returns the provider name that matched, or "".
func matchVPNProvider(isp, org string) string {
	hay := strings.ToLower(isp + " " + org)
	fields := strings.FieldsFunc(hay, func(r rune) bool {
		return !(r == '.' || (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9'))
	})
	tokens := make(map[string]bool, len(fields))
	for _, f := range fields {
		tokens[f] = true
	}
	for _, p := range knownVPNProviders {
		if strings.Contains(p, " ") {
			if strings.Contains(hay, p) {
				return p
			}
			continue
		}
		if tokens[p] {
			return p
		}
	}
	return ""
}
