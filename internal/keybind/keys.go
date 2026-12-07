// Package keybind maps PC keys and in-game gestures to proxy actions (toggle a hack or run a
// dot-command). The Windows keyboard hook lives in hook_windows.go; everything else is portable.
package keybind

import (
	"fmt"
	"strings"
)

// Mod is a modifier bit set.
type Mod uint8

const (
	ModCtrl Mod = 1 << iota
	ModAlt
	ModShift
	ModWin
)

var modOrder = []struct {
	bit  Mod
	name string
}{{ModCtrl, "Ctrl"}, {ModAlt, "Alt"}, {ModShift, "Shift"}, {ModWin, "Win"}}

// vkByName maps canonical key names to Windows virtual-key codes.
var vkByName = map[string]uint32{}

// nameByVK is the reverse of vkByName.
var nameByVK = map[uint32]string{}

func init() {
	add := func(name string, vk uint32) { vkByName[name] = vk; nameByVK[vk] = name }
	for c := 'A'; c <= 'Z'; c++ {
		add(string(c), uint32(c))
	}
	for c := '0'; c <= '9'; c++ {
		add(string(c), uint32(c))
	}
	for i := 1; i <= 24; i++ {
		add(fmt.Sprintf("F%d", i), uint32(0x70+i-1))
	}
	for i := 0; i <= 9; i++ {
		add(fmt.Sprintf("Numpad%d", i), uint32(0x60+i))
	}
	for name, vk := range map[string]uint32{
		"NumpadMultiply": 0x6A, "NumpadAdd": 0x6B, "NumpadSubtract": 0x6D, "NumpadDecimal": 0x6E, "NumpadDivide": 0x6F,
		"Space": 0x20, "Tab": 0x09, "Enter": 0x0D, "Backspace": 0x08, "CapsLock": 0x14,
		"Insert": 0x2D, "Delete": 0x2E, "Home": 0x24, "End": 0x23, "PageUp": 0x21, "PageDown": 0x22,
		"Up": 0x26, "Down": 0x28, "Left": 0x25, "Right": 0x27,
		"Pause": 0x13, "ScrollLock": 0x91,
		"Backquote": 0xC0, "Minus": 0xBD, "Equal": 0xBB, "BracketLeft": 0xDB, "BracketRight": 0xDD,
		"Backslash": 0xDC, "Semicolon": 0xBA, "Quote": 0xDE, "Comma": 0xBC, "Period": 0xBE, "Slash": 0xBF,
		"MouseX1": 0x05, "MouseX2": 0x06, "MouseMiddle": 0x04,
	} {
		add(name, vk)
	}
}

// aliases accepted when parsing, lowercased.
var keyAliases = map[string]string{
	"esc": "", "escape": "", // Escape is reserved: it closes menus in game
	"control": "Ctrl", "ctl": "Ctrl", "option": "Alt", "meta": "Win", "cmd": "Win", "super": "Win",
	"arrowup": "Up", "arrowdown": "Down", "arrowleft": "Left", "arrowright": "Right",
	"del": "Delete", "ins": "Insert", "pgup": "PageUp", "pgdn": "PageDown", "return": "Enter",
	"`": "Backquote", "-": "Minus", "=": "Equal", "[": "BracketLeft", "]": "BracketRight",
	"\\": "Backslash", ";": "Semicolon", "'": "Quote", ",": "Comma", ".": "Period", "/": "Slash",
}

func canonicalName(part string) (string, bool) {
	if a, ok := keyAliases[strings.ToLower(part)]; ok {
		return a, a != ""
	}
	for name := range vkByName {
		if strings.EqualFold(name, part) {
			return name, true
		}
	}
	for _, m := range modOrder {
		if strings.EqualFold(m.name, part) {
			return m.name, true
		}
	}
	return "", false
}

// Normalize parses a key combo such as "ctrl + shift + k", "f6" or "Numpad5" and returns its
// canonical form ("Ctrl+Shift+K"). Exactly one non-modifier key is required.
func Normalize(combo string) (string, error) {
	vk, mods, err := Parse(combo)
	if err != nil {
		return "", err
	}
	return Format(vk, mods), nil
}

// Parse returns the virtual-key code and modifiers of a combo.
func Parse(combo string) (uint32, Mod, error) {
	combo = strings.TrimSpace(combo)
	if combo == "" {
		return 0, 0, fmt.Errorf("empty key")
	}
	var mods Mod
	var key string
	parts := strings.Split(combo, "+")
	if strings.HasSuffix(combo, "++") || combo == "+" { // "Ctrl++" is not supported; use NumpadAdd/Equal
		return 0, 0, fmt.Errorf("unknown key %q", combo)
	}
	for _, raw := range parts {
		part := strings.TrimSpace(raw)
		name, ok := canonicalName(part)
		if !ok {
			return 0, 0, fmt.Errorf("unknown key %q", part)
		}
		isMod := false
		for _, m := range modOrder {
			if name == m.name {
				mods |= m.bit
				isMod = true
			}
		}
		if isMod {
			continue
		}
		if key != "" {
			return 0, 0, fmt.Errorf("%q has two keys; use one key plus Ctrl/Alt/Shift/Win", combo)
		}
		key = name
	}
	if key == "" {
		return 0, 0, fmt.Errorf("%q needs a key besides Ctrl/Alt/Shift/Win", combo)
	}
	return vkByName[key], mods, nil
}

// Format renders vk and mods canonically.
func Format(vk uint32, mods Mod) string {
	var b strings.Builder
	for _, m := range modOrder {
		if mods&m.bit != 0 {
			b.WriteString(m.name)
			b.WriteByte('+')
		}
	}
	b.WriteString(nameByVK[vk])
	return b.String()
}

// ActionLine turns a bind action into the dot-command it runs: a module id becomes ".t <id>",
// anything starting with a dot runs as is.
func ActionLine(action string) string {
	action = strings.TrimSpace(action)
	if action == "" || strings.HasPrefix(action, ".") {
		return action
	}
	return ".t " + action
}
