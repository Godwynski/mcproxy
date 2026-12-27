package proxy

import (
	"errors"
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
	if live := p.liveMacroMods(); len(live) > 0 {
		return live[0], nil
	}
	return nil, ErrNotInGame
}

// liveMacroMods is the macro module of every session.
func (p *Proxy) liveMacroMods() []*hack.MacroMod {
	var live []*hack.MacroMod
	for _, m := range p.liveHacks() {
		mod, _ := m.Module("macro")
		if mm, ok := mod.(*hack.MacroMod); ok {
			live = append(live, mm)
		}
	}
	return live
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
	mm, err := p.activeMacroMod()
	if err != nil {
		return err
	}
	return mm.Run(name)
}

// macroCommand runs one action line of a macro. A cut that was asked for is not an error.
func (s *session) macroCommand(line string) error {
	if err := s.command(line); !errors.Is(err, errDeliberateCut) {
		return err
	}
	return nil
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
