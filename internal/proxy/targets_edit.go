package proxy

import (
	"errors"

	"mcproxy/internal/config"
)

var errNoConfigFile = errors.New("this proxy has no config file")

// FileTargets returns the servers and Realms in the config file, and the list the proxy started with.
// The two differ until a restart.
func (p *Proxy) FileTargets() (saved, running []config.TargetConfig, err error) {
	p.mu.RLock()
	path := p.cfgState.path
	p.mu.RUnlock()
	if path == "" {
		return nil, nil, errNoConfigFile
	}
	c, err := config.Load(path)
	if err != nil {
		return nil, nil, err
	}
	running, _ = p.ConfiguredTargets()
	return c.TargetList(), running, nil
}

// SaveFileTargets writes the list to the config file. The running proxy picks its target at start,
// so nothing changes until a restart.
func (p *Proxy) SaveFileTargets(targets []config.TargetConfig) error {
	p.mu.RLock()
	path := p.cfgState.path
	p.mu.RUnlock()
	if path == "" {
		return errNoConfigFile
	}
	return config.SaveTargets(path, targets)
}
