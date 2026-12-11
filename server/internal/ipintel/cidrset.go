package ipintel

import (
	"bufio"
	"fmt"
	"net"
	"os"
	"sort"
	"strings"
)

// Local CIDR datasets
//
// Loads plain-text CIDR lists (one network per line, "#" comments allowed) into
// a form that answers membership in microseconds with no allocation.
//
// This exists so VPN/proxy classification can run entirely from local data, the
// same way GeoIP already does. The reference dataset is X4BNet/lists_vpn (MIT
// licensed, rebuilt daily by CI), which publishes two lists:
//
//	output/vpn/ipv4.txt         strictly known VPN provider networks
//	output/datacenter/ipv4.txt  VPN + datacenter, i.e. "not an eyeball network"
//
// Any equivalent list works; nothing here is provider-specific.
//
// IPv4 is stored as sorted, merged [start,end] uint32 ranges and probed with a
// binary search. IPv6 is kept as prefixes and scanned, because these lists carry
// very few v6 entries and a scan over a handful of prefixes beats the complexity
// of a second index.
type cidrSet struct {
	v4     []u32Range // sorted by start, non-overlapping
	v6     []*net.IPNet
	count  int    // networks accepted
	source string // file path, for diagnostics
}

type u32Range struct{ start, end uint32 }

func (s *cidrSet) loaded() bool { return s != nil && (len(s.v4) > 0 || len(s.v6) > 0) }

func (s *cidrSet) Len() int {
	if s == nil {
		return 0
	}
	return s.count
}

// contains reports whether ip falls in any network in the set.
func (s *cidrSet) contains(ip net.IP) bool {
	if s == nil || ip == nil {
		return false
	}
	if v4 := ip.To4(); v4 != nil {
		if len(s.v4) == 0 {
			return false
		}
		x := beU32(v4)
		// Rightmost range whose start <= x.
		i := sort.Search(len(s.v4), func(i int) bool { return s.v4[i].start > x }) - 1
		return i >= 0 && x <= s.v4[i].end
	}
	for _, n := range s.v6 {
		if n.Contains(ip) {
			return true
		}
	}
	return false
}

func beU32(b net.IP) uint32 {
	return uint32(b[0])<<24 | uint32(b[1])<<16 | uint32(b[2])<<8 | uint32(b[3])
}

// loadCIDRSet reads a CIDR list from disk. Bare addresses (no "/") are accepted
// as single hosts. Malformed lines are skipped rather than failing the load: a
// third-party list picking up one bad row must not disable detection entirely.
func loadCIDRSet(path string) (*cidrSet, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	set := &cidrSet{source: path}
	var ranges []u32Range

	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, ";") {
			continue
		}
		if i := strings.IndexAny(line, " \t#"); i > 0 {
			line = strings.TrimSpace(line[:i])
		}
		if !strings.Contains(line, "/") {
			// Bare address: treat as a /32 or /128.
			if ip := net.ParseIP(line); ip != nil {
				if v4 := ip.To4(); v4 != nil {
					x := beU32(v4)
					ranges = append(ranges, u32Range{x, x})
				} else {
					set.v6 = append(set.v6, &net.IPNet{IP: ip, Mask: net.CIDRMask(128, 128)})
				}
				set.count++
			}
			continue
		}
		_, n, err := net.ParseCIDR(line)
		if err != nil || n == nil {
			continue
		}
		if v4 := n.IP.To4(); v4 != nil {
			ones, bits := n.Mask.Size()
			if bits != 32 {
				continue
			}
			start := beU32(v4)
			end := start | ^maskU32(ones)
			ranges = append(ranges, u32Range{start, end})
		} else {
			set.v6 = append(set.v6, n)
		}
		set.count++
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}

	set.v4 = mergeRanges(ranges)
	if !set.loaded() {
		return nil, fmt.Errorf("%s contained no usable networks", path)
	}
	return set, nil
}

func maskU32(ones int) uint32 {
	if ones <= 0 {
		return 0
	}
	if ones >= 32 {
		return ^uint32(0)
	}
	return ^uint32(0) << (32 - ones)
}

// mergeRanges sorts and coalesces overlapping/adjacent ranges so the binary
// search in contains() can assume non-overlapping input. These lists routinely
// contain nested prefixes, and merging keeps the probe correct as well as smaller.
func mergeRanges(in []u32Range) []u32Range {
	if len(in) == 0 {
		return nil
	}
	sort.Slice(in, func(i, j int) bool {
		if in[i].start != in[j].start {
			return in[i].start < in[j].start
		}
		return in[i].end < in[j].end
	})
	out := in[:1]
	for _, r := range in[1:] {
		last := &out[len(out)-1]
		// Adjacent counts as overlapping, guarding the uint32 wrap at 255.255.255.255.
		if r.start <= last.end || (last.end != ^uint32(0) && r.start == last.end+1) {
			if r.end > last.end {
				last.end = r.end
			}
			continue
		}
		out = append(out, r)
	}
	return out
}
