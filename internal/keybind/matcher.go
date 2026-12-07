package keybind

// Matcher decides, key event by key event, whether a bind fires and whether the key should be
// swallowed so the game never sees it. It is OS-independent; the Windows hook feeds it.
type Matcher struct {
	Lookup   func(vk uint32, mods Mod) (string, bool)
	Bound    func(vk uint32) bool
	IsTarget func() bool // true when the game window (MuMu) is in front
	Mods     func() Mod  // modifiers held right now

	down      map[uint32]bool
	swallowed map[uint32]bool
}

func isModifierVK(vk uint32) bool {
	switch vk {
	case 0x10, 0x11, 0x12, 0xA0, 0xA1, 0xA2, 0xA3, 0xA4, 0xA5, 0x5B, 0x5C:
		return true
	}
	return false
}

// KeyDown handles a key press. It returns the action to run ("" for none) and whether to
// swallow the key. Auto-repeat presses never fire again but stay swallowed.
func (m *Matcher) KeyDown(vk uint32) (action string, swallow bool) {
	if m.down == nil {
		m.down, m.swallowed = map[uint32]bool{}, map[uint32]bool{}
	}
	if isModifierVK(vk) {
		return "", false
	}
	if m.down[vk] {
		return "", m.swallowed[vk]
	}
	m.down[vk] = true
	if m.Bound != nil && !m.Bound(vk) {
		return "", false
	}
	if m.IsTarget != nil && !m.IsTarget() {
		return "", false
	}
	var mods Mod
	if m.Mods != nil {
		mods = m.Mods()
	}
	a, ok := m.Lookup(vk, mods)
	if !ok {
		return "", false
	}
	m.swallowed[vk] = true
	return a, true
}

// KeyUp handles a key release and reports whether to swallow it (true when its press was).
func (m *Matcher) KeyUp(vk uint32) bool {
	if m.down == nil {
		return false
	}
	delete(m.down, vk)
	if m.swallowed[vk] {
		delete(m.swallowed, vk)
		return true
	}
	return false
}
