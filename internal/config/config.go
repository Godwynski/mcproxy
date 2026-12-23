// Package config loads and validates the proxy's config.json.
package config

import (
	"encoding/json"
	"fmt"
	"net"
	"os"
	"strconv"
	"strings"
)

// TargetConfig describes one named upstream target (either a Realm or a RakNet server).
type TargetConfig struct {
	Name            string `json:"name"`
	Realm           string `json:"realm,omitempty"`
	RemoteAddr      string `json:"remote_addr,omitempty"`
	RemoteTransport string `json:"remote_transport,omitempty"` // "raknet" (default) or "nethernet" for remote_addr
	Default         bool   `json:"default,omitempty"`
}

type Config struct {
	ListenAddr      string            `json:"listen_addr"`
	ListenTransport string            `json:"listen_transport"`
	RemoteAddr      string            `json:"remote_addr,omitempty"`      // a server host:port, or
	RemoteTransport string            `json:"remote_transport,omitempty"` // "raknet" (default) or "nethernet" for remote_addr
	Realm           string            `json:"realm,omitempty"`            // a Realm name; exactly one of the two
	TokenCache      string            `json:"token_cache"`
	Targets         []TargetConfig    `json:"targets,omitempty"`
	Aliases         map[string]string `json:"aliases,omitempty"`
	AutoPresets     map[string]string `json:"auto_presets,omitempty"`
	HotReload       bool              `json:"hot_reload,omitempty"`

	explicitTransport bool
}

// Load reads path, fills defaults and validates the result with field-level errors.
func Load(path string) (Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return Config{}, fmt.Errorf("read config: %w", err)
	}
	c := Config{ListenAddr: "127.0.0.1:19132", TokenCache: "token.json"}
	if err := json.Unmarshal(data, &c); err != nil {
		return Config{}, fmt.Errorf("parse %s: %w", path, err)
	}
	if err := checkAddr("listen_addr", c.ListenAddr, true); err != nil {
		return Config{}, err
	}

	var defaultRealm string
	if len(c.Targets) > 0 {
		if c.RemoteAddr != "" || c.Realm != "" {
			return Config{}, fmt.Errorf("targets: cannot combine with top-level realm or remote_addr")
		}
		seen := make(map[string]bool, len(c.Targets))
		defaultIdx := -1
		for i, tgt := range c.Targets {
			name := strings.TrimSpace(tgt.Name)
			if name == "" || name != tgt.Name || strings.ContainsAny(name, " \t\r\n") || len(name) > 64 {
				return Config{}, fmt.Errorf("targets[%d].name: must be 1-64 chars without whitespace", i)
			}
			key := strings.ToLower(name)
			if seen[key] {
				return Config{}, fmt.Errorf("targets[%d].name: duplicate target %q", i, name)
			}
			seen[key] = true
			switch {
			case tgt.RemoteAddr != "" && tgt.Realm != "":
				return Config{}, fmt.Errorf("targets[%d]: set remote_addr or realm, not both", i)
			case tgt.Realm == "":
				if err := checkAddr(fmt.Sprintf("targets[%d].remote_addr", i), tgt.RemoteAddr, false); err != nil {
					return Config{}, fmt.Errorf("%w (or set realm)", err)
				}
			}
			if tgt.RemoteTransport != "" {
				rt, err := validateRemoteTransport(fmt.Sprintf("targets[%d].remote_transport", i), tgt.RemoteTransport)
				if err != nil {
					return Config{}, err
				}
				c.Targets[i].RemoteTransport = rt
			}
			if tgt.Default {
				if defaultIdx >= 0 {
					return Config{}, fmt.Errorf("targets[%d].default: multiple default targets", i)
				}
				defaultIdx = i
			}
		}
		if defaultIdx < 0 {
			defaultIdx = 0
		}
		defaultRealm = c.Targets[defaultIdx].Realm
	} else {
		switch {
		case c.RemoteAddr != "" && c.Realm != "":
			return Config{}, fmt.Errorf("set remote_addr or realm, not both")
		case c.Realm == "":
			if err := checkAddr("remote_addr", c.RemoteAddr, false); err != nil {
				return Config{}, fmt.Errorf("%w (or set realm)", err)
			}
		}
		defaultRealm = c.Realm
	}

	rt, err := validateRemoteTransport("remote_transport", c.RemoteTransport)
	if err != nil {
		return Config{}, err
	}
	c.RemoteTransport = rt

	if c.TokenCache == "" {
		return Config{}, fmt.Errorf("token_cache must not be empty")
	}
	if c.ListenTransport != "" {
		c.explicitTransport = true
	} else {
		c.ListenTransport = "raknet"
		if defaultRealm != "" {
			c.ListenTransport = "nethernet"
		}
	}
	if err := validateTransport(c.ListenTransport, c.ListenAddr); err != nil {
		return Config{}, err
	}
	if err := validateAliases(c.Aliases); err != nil {
		return Config{}, err
	}
	if err := validateAutoPresets(c.AutoPresets); err != nil {
		return Config{}, err
	}
	return c, nil
}

func validateRemoteTransport(field, transport string) (string, error) {
	norm := strings.ToLower(strings.TrimSpace(transport))
	switch norm {
	case "", "raknet", "nethernet":
		return norm, nil
	default:
		return "", fmt.Errorf("%s must be \"raknet\" or \"nethernet\", got %q", field, transport)
	}
}

func validateTransport(transport, listenAddr string) error {
	host, _, _ := net.SplitHostPort(listenAddr)
	switch transport {
	case "raknet":
		// The proxy joins the target on the signed-in account, so a LAN-reachable listener lets anyone play as you.
		if ip := net.ParseIP(host); ip == nil || !ip.IsLoopback() {
			return fmt.Errorf("listen_addr for RakNet must be a loopback address such as 127.0.0.1")
		}
		return nil
	case "nethernet":
		if host != "127.0.0.1" {
			return fmt.Errorf("listen_addr for NetherNet must use 127.0.0.1")
		}
		return nil
	default:
		return fmt.Errorf("listen_transport must be nethernet or raknet")
	}
}

func validateAliases(aliases map[string]string) error {
	seen := make(map[string]string, len(aliases))
	for k, v := range aliases {
		trimmedKey := strings.TrimSpace(k)
		norm := strings.ToLower(strings.TrimPrefix(trimmedKey, "."))
		if norm == "" || trimmedKey != k || strings.ContainsAny(norm, " \t\r\n") {
			return fmt.Errorf("aliases[%q]: alias name must be non-empty without whitespace", k)
		}
		if prev, dup := seen[norm]; dup {
			return fmt.Errorf("aliases[%q]: duplicates alias %q", k, prev)
		}
		seen[norm] = k
		tv := strings.TrimSpace(v)
		if tv == "" || !strings.HasPrefix(tv, ".") {
			return fmt.Errorf("aliases[%q]: expansion %q must start with '.'", k, v)
		}
	}
	return nil
}

func validateAutoPresets(m map[string]string) error {
	for targetID, preset := range m {
		if err := validateTargetID(targetID); err != nil {
			return fmt.Errorf("auto_presets[%q]: %w", targetID, err)
		}
		if err := validatePresetName(preset); err != nil {
			return fmt.Errorf("auto_presets[%q]: %w", targetID, err)
		}
	}
	return nil
}

func validatePresetName(name string) error {
	if len(name) == 0 || len(name) > 48 {
		return fmt.Errorf("preset name %q must be 1-48 chars", name)
	}
	if name != strings.Join(strings.Fields(name), " ") {
		return fmt.Errorf("preset name %q must use single spaces between words", name)
	}
	for _, r := range name {
		isAlpha := (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z')
		isDigit := r >= '0' && r <= '9'
		if !isAlpha && !isDigit && r != '-' && r != '_' && r != ' ' {
			return fmt.Errorf("preset name %q contains invalid character %q", name, r)
		}
	}
	return nil
}

// TargetList returns the configured targets, or a single "default" entry for legacy configs.
func (c Config) TargetList() []TargetConfig {
	if len(c.Targets) > 0 {
		out := make([]TargetConfig, len(c.Targets))
		copy(out, c.Targets)
		hasDefault := false
		for _, t := range out {
			if t.Default {
				hasDefault = true
				break
			}
		}
		if !hasDefault {
			out[0].Default = true
		}
		return out
	}
	return []TargetConfig{{
		Name:            "default",
		Realm:           c.Realm,
		RemoteAddr:      c.RemoteAddr,
		RemoteTransport: c.RemoteTransport,
		Default:         true,
	}}
}

// SelectTarget resolves a target by name (or the default target when name is empty) and
// returns a copy of Config with Realm/RemoteAddr and ListenTransport populated for it.
func (c Config) SelectTarget(name string) (Config, string, error) {
	name = strings.TrimSpace(name)
	if len(c.Targets) == 0 {
		if name != "" && !strings.EqualFold(name, "default") {
			return Config{}, "", fmt.Errorf("target %q not found (no targets list configured)", name)
		}
		return c, "default", nil
	}
	var chosen TargetConfig
	found := false
	if name == "" {
		chosen = c.Targets[0]
		for _, t := range c.Targets {
			if t.Default {
				chosen = t
				break
			}
		}
		found = true
	} else {
		for _, t := range c.Targets {
			if strings.EqualFold(t.Name, name) {
				chosen = t
				found = true
				break
			}
		}
	}
	if !found {
		names := make([]string, len(c.Targets))
		for i, t := range c.Targets {
			names[i] = t.Name
		}
		return Config{}, "", fmt.Errorf("target %q not found; available: %s", name, strings.Join(names, ", "))
	}
	out := c
	out.Realm = chosen.Realm
	out.RemoteAddr = chosen.RemoteAddr
	if rt := strings.ToLower(strings.TrimSpace(chosen.RemoteTransport)); rt != "" {
		out.RemoteTransport = rt
	}
	if !out.explicitTransport {
		out.ListenTransport = "raknet"
		if out.Realm != "" {
			out.ListenTransport = "nethernet"
		}
	}
	if err := validateTransport(out.ListenTransport, out.ListenAddr); err != nil {
		return Config{}, "", err
	}
	return out, chosen.Name, nil
}

func checkAddr(field, addr string, hostOptional bool) error {
	if addr == "" {
		return fmt.Errorf("%s is required (host:port)", field)
	}
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("%s %q: %w", field, addr, err)
	}
	if host == "" && !hostOptional {
		return fmt.Errorf("%s %q: missing host", field, addr)
	}
	if p, err := strconv.Atoi(port); err != nil || p < 1 || p > 65535 {
		return fmt.Errorf("%s %q: port must be 1-65535", field, addr)
	}
	return nil
}
