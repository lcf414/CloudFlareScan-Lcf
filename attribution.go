package main

import (
	"net/netip"
	"strings"
)

// Published Cloudflare proxy prefixes. Keep separate from the scanner's candidate ranges.
// https://www.cloudflare.com/ips/
var cloudflareProxyPrefixes = func() []netip.Prefix {
	ranges := strings.Fields(`
173.245.48.0/20 103.21.244.0/22 103.22.200.0/22 103.31.4.0/22
141.101.64.0/18 108.162.192.0/18 190.93.240.0/20 188.114.96.0/20
197.234.240.0/22 198.41.128.0/17 162.158.0.0/15 104.16.0.0/13
104.24.0.0/14 172.64.0.0/13 131.0.72.0/22
2400:cb00::/32 2606:4700::/32 2803:f800::/32 2405:b500::/32
2405:8100::/32 2a06:98c0::/29 2c0f:f248::/32`)
	prefixes := make([]netip.Prefix, 0, len(ranges))
	for _, value := range ranges {
		prefixes = append(prefixes, netip.MustParsePrefix(value))
	}
	return prefixes
}()

func siteAttribution(ip, regionCode, name string) string {
	location := "机房未识别"
	if code := recognizedRegionCode(regionCode); code != "" {
		location = code
		if city := exportRegionName(code, name); city != code {
			location = code + "（" + city + "）"
		}
	}
	provider := "商家未知"
	if address, err := netip.ParseAddr(ip); err == nil {
		address = address.Unmap()
		for _, prefix := range cloudflareProxyPrefixes {
			if prefix.Contains(address) {
				provider = "Cloudflare"
				break
			}
		}
	}
	return location + " / " + provider
}
