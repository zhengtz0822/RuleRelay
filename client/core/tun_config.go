package main

import (
	"fmt"
	"net/netip"
	"strings"
)

const (
	tunDevice = "RuleRelay Auto"
	tunIPv6   = "fd74:5252:101::1/126"
	fakeIPv4  = "198.18.0.1/16"
	fakeIPv6  = "fd74:5252:100::/64"
)

func tunConfig(config clientConfig, proxyPort int, controller, secret string, exclusions, dns []string) map[string]any {
	rules := make([]string, 0, len(config.Rules)*2+1)
	routes := []string{netip.MustParsePrefix(fakeIPv4).Masked().String(), fakeIPv6}
	fakeRules := make([]string, 0, len(config.Rules)+2)
	if config.Relay.Address != "" {
		if relayEndpoint, err := parseTarget(config.Relay.Address); err == nil {
			if _, err := netip.ParseAddr(relayEndpoint.Host); err != nil {
				fakeRules = append(fakeRules, "DOMAIN,"+relayEndpoint.Host+",real-ip")
			}
		}
	}
	for _, entry := range config.Rules {
		predicate := "DOMAIN," + entry.Host
		if ip, err := netip.ParseAddr(entry.Host); err == nil {
			prefix := netip.PrefixFrom(ip, ip.BitLen()).String()
			predicate = "IP-CIDR," + prefix + ",no-resolve"
			if entry.Action != direct {
				routes = append(routes, prefix)
			}
		} else {
			if strings.HasPrefix(entry.Host, "*.") {
				predicate = "DOMAIN-WILDCARD," + entry.Host
			}
			// A matching domain must remain available for port-based decisions after DNS resolution.
			if entry.Action != direct {
				fakeRules = append(fakeRules, predicate+",fake-ip")
			}
		}
		filters := []string{predicate}
		if entry.Port != 0 {
			filters = append(filters, fmt.Sprintf("DST-PORT,%d", entry.Port))
		}
		switch entry.Action {
		case relay:
			// HTTP CONNECT supports TCP. An explicitly relayed UDP flow must not fall through to DIRECT.
			rules = append(rules, mihomoRule(append([]string{"NETWORK,UDP"}, filters...), "REJECT"))
			rules = append(rules, mihomoRule(filters, "RuleRelay"))
		case direct:
			rules = append(rules, mihomoRule(filters, "DIRECT"))
		case block:
			rules = append(rules, mihomoRule(filters, "REJECT"))
		}
	}
	fallback := "DIRECT"
	if config.DefaultAction == block {
		fallback = "REJECT"
		routes = []string{"0.0.0.0/0", "::/0"}
	}
	rules = append(rules, "MATCH,"+fallback)
	fakeRules = append(fakeRules, "MATCH,real-ip")
	dnsSettings := map[string]any{
		"enable": true, "ipv6": true, "enhanced-mode": "fake-ip", "fake-ip-range": fakeIPv4,
		"fake-ip-range6": fakeIPv6, "fake-ip-filter-mode": "rule", "fake-ip-filter": fakeRules,
		"fake-ip-ttl": 5, "nameserver": dns,
	}
	if len(dns) > 0 && dns[0] != "system" {
		dnsSettings["default-nameserver"] = dns
	}
	return map[string]any{
		"mode": "rule", "ipv6": true, "log-level": "warning", "allow-lan": false,
		"external-controller": controller, "secret": secret, "find-process-mode": "off",
		"tun": map[string]any{
			"enable": false, "device": tunDevice, "stack": "mixed", "auto-route": true,
			"auto-detect-interface": true, "strict-route": false, "dns-mode": "native",
			"dns-hijack":    []string{"any:53", "tcp://any:53"},
			"inet6-address": []string{tunIPv6}, "route-address": routes, "route-exclude-address": exclusions,
		},
		"dns":     dnsSettings,
		"proxies": []map[string]any{{"name": "RuleRelay", "type": "http", "server": "127.0.0.1", "port": proxyPort}},
		"rules":   rules,
	}
}

func mihomoRule(predicates []string, action string) string {
	if len(predicates) == 1 {
		return predicates[0] + "," + action
	}
	return "AND,((" + strings.Join(predicates, "),(") + "))," + action
}

func tunBridgeConfig(config clientConfig) clientConfig {
	config.DefaultAction = block
	config.Rules = append([]rule(nil), config.Rules...)
	for index, entry := range config.Rules {
		if entry.Action == direct {
			config.Rules[index].Action = block
		}
	}
	return config
}
