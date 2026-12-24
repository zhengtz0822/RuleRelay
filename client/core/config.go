package main

import (
	"errors"
	"fmt"
	"net/netip"
	"rule-relay/internal/wire"
)

type rule = wire.Rule
type action = wire.Action
type target = wire.Target

const (
	direct = wire.Direct
	relay  = wire.Relay
	block  = wire.Block
)

func parseTarget(input string) (target, error) { return wire.ParseTarget(input) }
func normalizeRule(r rule) (rule, error)       { return wire.NormalizeRule(r) }

type relayConnection struct {
	Address     string `json:"address"`
	ServerName  string `json:"serverName,omitempty"`
	TokenEnv    string `json:"tokenEnv"`
	CAFile      string `json:"caFile"`
	dialAddress string
}

type clientConfig struct {
	SyncRules     bool            `json:"syncRules"`
	Listen        string          `json:"listen"`
	Relay         relayConnection `json:"relay"`
	Rules         []rule          `json:"rules"`
	DefaultAction action          `json:"defaultAction"`
	Presence      presenceFields  `json:"presence"`
}

func loadClientConfig(path string) (clientConfig, error) {
	config := clientConfig{Listen: "127.0.0.1:8780", DefaultAction: direct}
	if err := wire.ReadConfig(path, &config); err != nil {
		return config, err
	}
	if !config.Presence.Normalize() {
		return config, errors.New("presence nickname or system contains unsupported characters or is too long")
	}
	listen, err := parseTarget(config.Listen)
	if err != nil {
		return config, fmt.Errorf("listen: %w", err)
	}
	addr, err := netip.ParseAddr(listen.Host)
	if err != nil || !addr.IsLoopback() {
		return config, errors.New("client listen must be a loopback IP address and port")
	}
	config.Listen = listen.String()
	if config.DefaultAction != direct && config.DefaultAction != block {
		return config, errors.New("defaultAction must be direct or block")
	}
	for index, entry := range config.Rules {
		entry, err := normalizeRule(entry)
		if err != nil {
			return config, fmt.Errorf("rule %d: %w", index+1, err)
		}
		if entry.Action == relay && config.Relay.Address == "" {
			return config, fmt.Errorf("rule %d: relay.address is required", index+1)
		}
		config.Rules[index] = entry
	}
	if config.Relay.Address != "" {
		destination, err := parseTarget(config.Relay.Address)
		if err != nil {
			return config, fmt.Errorf("relay.address: %w", err)
		}
		config.Relay.Address = destination.String()
	}
	if config.Relay.ServerName != "" {
		name, err := wire.NormalizeHost(config.Relay.ServerName)
		if err != nil {
			return config, fmt.Errorf("relay.serverName: %w", err)
		}
		config.Relay.ServerName = name
	}
	config.Relay.CAFile = wire.RelativeTo(path, config.Relay.CAFile)
	return config, nil
}

func (c clientConfig) route(destination target) action {
	return wire.Route(c.Rules, destination, c.DefaultAction)
}
