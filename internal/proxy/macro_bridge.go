package proxy

import (
	"path/filepath"

	"mcproxy/internal/hack"
	"mcproxy/internal/macro"
)

// MacrosFilePath returns the macros.json path inside the proxy's shared app data dir.
func (p *Proxy) MacrosFilePath() string {
	dir := p.resolvedDataDir()
	if dir == "" {
		return ""
	}
	return filepath.Join(dir, "macros.json")
}

func (p *Proxy) activeMacroMod() (*hack.MacroMod, error) {
	m, err := p.activeHacks()
	if err != nil {
		return nil, err
	}
	mod, ok := m.Module("macro")
	if !ok {
		return nil, ErrNotInGame
	}
	mm, ok := mod.(*hack.MacroMod)
	if !ok {
		return nil, ErrNotInGame
	}
	return mm, nil
}

// MacroStatus returns live macro statuses from the active session, or nil when idle.
func (p *Proxy) MacroStatus() []macro.Status {
	mm, err := p.activeMacroMod()
	if err != nil {
		return nil
	}
	return mm.Engine().Status()
}

// MacroRun starts a named macro in the active session (enabling the macro module if needed).
func (p *Proxy) MacroRun(name string) error {
	m, err := p.activeHacks()
	if err != nil {
		return err
	}
	mm, err := p.activeMacroMod()
	if err != nil {
		return err
	}
	if !mm.Enabled() {
		if err := m.SetEnabled("macro", true); err != nil {
			return err
		}
	}
	return mm.Engine().Start(name)
}

// MacroStop stops a named macro (or all macros when name is empty) in the active session.
func (p *Proxy) MacroStop(name string) error {
	mm, err := p.activeMacroMod()
	if err != nil {
		return err
	}
	return mm.Engine().Stop(name)
}

// MacroReload reloads macros.json in the active session.
func (p *Proxy) MacroReload() error {
	mm, err := p.activeMacroMod()
	if err != nil {
		return err
	}
	return mm.Reload()
}
