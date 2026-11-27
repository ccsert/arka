package config

import (
	"fmt"
	"net/netip"
	"os"
	"strconv"
	"strings"
)

const DefaultLoginRate = 20

type HTTPHardening struct {
	TrustedProxies     []netip.Prefix
	LoginRatePerMinute int
	HSTSEnabled        bool
}

func loadHTTPHardening() (HTTPHardening, error) {
	var cfg HTTPHardening
	var err error
	cfg.LoginRatePerMinute, err = envIntOr("ARKA_LOGIN_RATE_LIMIT_PER_MINUTE", DefaultLoginRate)
	if err != nil || cfg.LoginRatePerMinute < 1 {
		return cfg, fmt.Errorf("ARKA_LOGIN_RATE_LIMIT_PER_MINUTE must be a positive integer")
	}
	cfg.HSTSEnabled, err = strconv.ParseBool(envOr("ARKA_HSTS_ENABLED", "false"))
	if err != nil {
		return cfg, fmt.Errorf("invalid ARKA_HSTS_ENABLED: %w", err)
	}
	raw := strings.TrimSpace(os.Getenv("ARKA_TRUSTED_PROXIES"))
	if raw == "" {
		return cfg, nil
	}
	for _, v := range strings.Split(raw, ",") {
		v = strings.TrimSpace(v)
		prefix, err := netip.ParsePrefix(v)
		if err != nil {
			ip, err := netip.ParseAddr(v)
			if err != nil || ip.Zone() != "" {
				return cfg, fmt.Errorf("invalid ARKA_TRUSTED_PROXIES address or CIDR %q", v)
			}
			ip = ip.Unmap()
			prefix = netip.PrefixFrom(ip, ip.BitLen())
		} else if prefix.Addr().Is4In6() {
			if prefix.Bits() < 96 {
				return cfg, fmt.Errorf("invalid mapped IPv4 prefix in ARKA_TRUSTED_PROXIES %q", v)
			}
			prefix = netip.PrefixFrom(prefix.Addr().Unmap(), prefix.Bits()-96)
		}
		cfg.TrustedProxies = append(cfg.TrustedProxies, prefix.Masked())
	}
	return cfg, nil
}
