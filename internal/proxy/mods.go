package proxy

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"mcproxy/internal/hack"
	"mcproxy/internal/nav"
	"mcproxy/internal/supervise"
	"mcproxy/internal/xray"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

type modMenuState struct {
	formSequence  uint32
	upstreamForms map[uint32]uint32
	menuID        uint32
	menuActions   []func() error
	activeMenu    func(retries int) error
	retries       int

	worldCoordinates protocol.GameRule
	coordinates      *bool
}

type formButton struct {
	Text string `json:"text"`
}

type actionForm struct {
	Type    string       `json:"type"`
	Title   string       `json:"title"`
	Content string       `json:"content"`
	Buttons []formButton `json:"buttons"`
}

// onOffChat is onOffLabel for a chat line, in the colors every module uses there.
func onOffChat(enabled bool) string {
	if enabled {
		return "§aON§r"
	}
	return "§cOFF§r"
}

func onOffLabel(enabled bool) string {
	if enabled {
		return "On"
	}
	return "Off"
}

func (s *session) sendMenuLocked(title, content string, buttons []formButton, actions []func() error, reopen func(retries int) error, retries int) error {
	content = hack.GameText(content)
	for i := range buttons {
		buttons[i].Text = hack.GameText(buttons[i].Text)
	}
	form := actionForm{
		Type:    "form",
		Title:   title,
		Content: content,
		Buttons: buttons,
	}
	data, err := json.Marshal(form)
	if err != nil {
		return err
	}
	m := &s.mods
	m.formSequence++
	m.menuID = m.formSequence
	m.menuActions = actions
	m.activeMenu = reopen
	m.retries = retries
	return s.client.WritePacket(&packet.ModalFormRequest{FormID: m.menuID, FormData: data})
}

func (s *session) activeSummaryLocked() string {
	var active []string
	if s.xray {
		active = append(active, "X-ray ("+filterLabel(s.currentFilter())+")")
	}
	if s.visuals != nil {
		if s.visuals.Daylight() {
			active = append(active, "Daylight")
		}
		if s.visuals.ClearWeather() {
			active = append(active, "Clear Weather")
		}
		if s.visuals.NightVision() {
			active = append(active, "Night Vision")
		}
	}
	if s.mods.coordinates != nil {
		active = append(active, "Coords: "+onOffLabel(*s.mods.coordinates))
	}
	if s.hudEnabled {
		active = append(active, "HUD")
	}
	if s.selectedWP != nil {
		active = append(active, "WP: "+s.selectedWP.Name)
	}
	if len(active) == 0 {
		return "Active: none"
	}
	return "Active: " + strings.Join(active, ", ")
}

func (s *session) openModsLocked(retries int) error {
	var buttons []formButton
	var actions []func() error
	add := func(label string, fn func() error) {
		buttons = append(buttons, formButton{Text: label})
		actions = append(actions, fn)
	}

	content := s.activeSummaryLocked()
	if s.target.Name != "" {
		content = "World: " + s.target.Name + "\n" + content
	}
	if !s.privateAllowed {
		content += "\nPrivate modules disabled: " + s.privateReason
		add("Panic\nTurn everything off", s.panicLocked)
		return s.sendMenuLocked("mcproxy", content, buttons, actions, s.openModsLocked, retries)
	}

	if s.hacks != nil {
		add("Modules\nCombat, movement, player and more", func() error { return s.hacks.OpenGUI(0) })
	}
	add("Render & X-ray\nOres, daylight, weather", func() error { return s.openVisibilityMenuLocked(0) })
	add("Navigation & HUD\nCoordinates, waypoints", func() error { return s.openNavigationMenuLocked(0) })
	if s.hacks != nil {
		add("Presets\nLoad a saved setup", func() error { return s.openPresetsMenuLocked(0) })
	}
	add("Panic\nTurn everything off", s.panicLocked)

	return s.sendMenuLocked("mcproxy", content, buttons, actions, s.openModsLocked, retries)
}

func (s *session) openPresetsMenuLocked(retries int) error {
	var buttons []formButton
	var actions []func() error
	add := func(label string, fn func() error) {
		buttons = append(buttons, formButton{Text: label})
		actions = append(actions, fn)
	}
	names, _ := s.hacks.ListPresets()
	content := "Tap a preset to load it. It sets the modules and the X-ray, daylight and HUD tools."
	if len(names) == 0 {
		content = "No presets yet. Type .preset save <name> in chat, or use Modules > Presets in the launcher."
	}
	for _, n := range names {
		presetName := n
		add(presetName, func() error {
			_, world, err := s.hacks.LoadPresetWithWorld(presetName)
			if err != nil {
				return s.say("Preset error: " + err.Error())
			}
			s.applyWorldPresetStateLocked(world)
			return s.say("Loaded preset " + presetName + ".")
		})
	}
	add("Back", func() error { return s.openModsLocked(0) })
	return s.sendMenuLocked("Presets", content, buttons, actions, s.openPresetsMenuLocked, retries)
}

func (s *session) openVisibilityMenuLocked(retries int) error {
	var buttons []formButton
	var actions []func() error
	add := func(label string, fn func() error) {
		buttons = append(buttons, formButton{Text: label})
		actions = append(actions, fn)
	}

	content := "What you see in this world. Only your screen changes."
	if s.hashed {
		label := filterLabel(s.currentFilter())
		add("X-ray: "+onOffLabel(s.xray), s.toggleXrayLocked)
		add("X-ray shows: "+label, func() error { return s.openXrayPresetsMenuLocked(0) })
	} else {
		content += "\nX-ray is unavailable: server does not use block network ID hashes."
	}

	if s.visuals != nil {
		add("Daylight: "+onOffLabel(s.visuals.Daylight()), s.toggleDaylightLocked)
		add("Clear weather: "+onOffLabel(s.visuals.ClearWeather()), s.toggleClearWeatherLocked)
	}
	add("Back", func() error { return s.openModsLocked(0) })

	return s.sendMenuLocked("Render & X-ray", content, buttons, actions, s.openVisibilityMenuLocked, retries)
}

func (s *session) openXrayPresetsMenuLocked(retries int) error {
	var buttons []formButton
	var actions []func() error
	add := func(label string, fn func() error) {
		buttons = append(buttons, formButton{Text: label})
		actions = append(actions, fn)
	}
	cur := s.currentFilter().Config().Preset
	content := "Choose what X-ray outlines."
	for _, p := range xray.Presets() {
		id := p.ID
		mark := ""
		if cur == id {
			mark = " (chosen)"
		}
		add(p.Label+mark, func() error { return s.showXrayPresetLocked(id, "") })
	}
	add("Storage only (chests, barrels, shulkers)", func() error { return s.handleXrayCommandLocked([]string{"storage"}) })
	add("Choose single ores", func() error { return s.openXrayOresMenuLocked(0) })
	add("Back", func() error { return s.openVisibilityMenuLocked(0) })
	return s.sendMenuLocked("X-ray shows", content, buttons, actions, s.openXrayPresetsMenuLocked, retries)
}

func (s *session) openXrayOresMenuLocked(retries int) error {
	var buttons []formButton
	var actions []func() error
	add := func(label string, fn func() error) {
		buttons = append(buttons, formButton{Text: label})
		actions = append(actions, fn)
	}
	selected := s.currentFilter().SelectedOres()
	for _, group := range xray.Catalog() {
		id := group.ID
		label := group.Label
		on := selected[id]
		add(label+": "+onOffLabel(on), func() error {
			cur := s.currentFilter()
			next := cur.SelectedOres()
			next[id] = !on
			f, err := xray.NewFilter(xray.Config{
				Preset:       xray.PresetCustom,
				SelectedOres: next,
			})
			if err != nil {
				return s.say("Ore filter error: " + err.Error())
			}
			s.xrayFilter = f
			if s.xray {
				if err := s.syncOutlinesLocked(true); err != nil {
					return err
				}
			}
			return s.openXrayOresMenuLocked(0)
		})
	}
	add("Back", func() error { return s.openXrayPresetsMenuLocked(0) })
	return s.sendMenuLocked("Single ores", "Tap an ore to switch its outline.", buttons, actions, s.openXrayOresMenuLocked, retries)
}

func (s *session) openNavigationMenuLocked(retries int) error {
	var buttons []formButton
	var actions []func() error
	add := func(label string, fn func() error) {
		buttons = append(buttons, formButton{Text: label})
		actions = append(actions, fn)
	}

	var lines []string
	if s.nav != nil {
		snap := s.nav.Snapshot()
		if snap.HasPosition {
			lines = append(lines, fmt.Sprintf("Position: %d, %d, %d (%s, facing %s)",
				int(math.Floor(float64(snap.X))), int(math.Floor(float64(snap.Y))), int(math.Floor(float64(snap.Z))),
				nav.DimensionTag(snap.Dimension), snap.Heading))
			if s.entities != nil {
				cnt, nearest := s.entities.NearbyHostiles(snap.X, snap.Y, snap.Z, 32)
				if cnt > 0 && nearest != nil {
					lines = append(lines, fmt.Sprintf("Nearby hostiles (32m): %d (closest %.0fm)", cnt, nearest.Distance))
				} else {
					lines = append(lines, "Nearby hostiles (32m): 0")
				}
			}
		}
		if snap.LastDeath.Valid {
			lines = append(lines, fmt.Sprintf("Last death: %d, %d, %d (%s)",
				int(math.Floor(float64(snap.LastDeath.X))), int(math.Floor(float64(snap.LastDeath.Y))), int(math.Floor(float64(snap.LastDeath.Z))),
				nav.DimensionTag(snap.LastDeath.Dimension)))
		}
	}
	if s.selectedWP != nil {
		lines = append(lines, "Active waypoint: "+s.selectedWP.Name+" ("+nav.DimensionTag(s.selectedWP.Dimension)+")")
	}
	content := strings.Join(lines, "\n")
	if content == "" {
		content = "Navigation and HUD controls for this session."
	}

	shown, _ := s.mods.worldCoordinates.Value.(bool)
	coordinatesLabel := "World default (" + onOffLabel(shown) + ")"
	if s.mods.coordinates != nil {
		shown = *s.mods.coordinates
		coordinatesLabel = onOffLabel(shown)
	}
	add("Coordinates: "+coordinatesLabel, func() error {
		next := !shown
		return s.setCoordinatesLocked(&next)
	})
	if s.mods.coordinates != nil {
		add("Coordinates: use world default", func() error { return s.setCoordinatesLocked(nil) })
	}
	add("Actionbar HUD: "+onOffLabel(s.hudEnabled), func() error { return s.setHUDLocked(!s.hudEnabled) })
	if s.waypoints != nil && s.target.ID != "" {
		add("Waypoints", func() error { return s.openWaypointsMenuLocked(0) })
	}
	add("Say my position in chat", s.reportPositionLocked)
	add("Back", func() error { return s.openModsLocked(0) })

	return s.sendMenuLocked("Navigation & HUD", content, buttons, actions, s.openNavigationMenuLocked, retries)
}

// openWaypointsMenuLocked lists the waypoints of the player's dimension; the others are one button away.
func (s *session) openWaypointsMenuLocked(retries int) error {
	here, elsewhere := s.waypointsHereLocked()
	return s.openWaypointListLocked(here, len(elsewhere), retries)
}

func (s *session) openWaypointListLocked(wps []nav.Waypoint, elsewhere, retries int) error {
	var buttons []formButton
	var actions []func() error
	add := func(label string, fn func() error) {
		buttons = append(buttons, formButton{Text: label})
		actions = append(actions, fn)
	}
	content := fmt.Sprintf("Saved waypoints for this world (%d/%d). Use .wp add <name> to save a named location.", len(s.waypoints.List(s.target.ID)), nav.MaxWaypointsPerTarget)
	if elsewhere > 0 && len(wps) == 0 {
		content = "No waypoints in this dimension yet. Use .wp add <name> to save a named location."
	}
	if s.selectedWP != nil {
		add("Stop tracking "+s.selectedWP.Name, func() error {
			s.selectedWP = nil
			if err := s.syncBeaconsLocked(); err != nil {
				return err
			}
			return s.say("Stopped tracking.")
		})
	}
	for _, wp := range wps {
		w := wp
		label := fmt.Sprintf("%s\n%d, %d, %d (%s)", w.Name, int(math.Floor(float64(w.X))), int(math.Floor(float64(w.Y))), int(math.Floor(float64(w.Z))), nav.DimensionTag(w.Dimension))
		add(label, func() error {
			s.selectedWP = &w
			if err := s.syncBeaconsLocked(); err != nil {
				return err
			}
			return s.say(fmt.Sprintf("Selected waypoint %q (%s).", w.Name, nav.DimensionTag(w.Dimension)))
		})
	}
	if elsewhere > 0 {
		add(fmt.Sprintf("Other dimensions (%d)", elsewhere), func() error {
			_, others := s.waypointsHereLocked()
			return s.openWaypointListLocked(others, 0, 0)
		})
	}
	add("Back", func() error { return s.openNavigationMenuLocked(0) })
	return s.sendMenuLocked("Waypoints", content, buttons, actions, func(n int) error {
		return s.openWaypointListLocked(wps, elsewhere, n)
	}, retries)
}

func parseOnOffArg(args []string, current bool) (bool, bool) {
	if len(args) == 0 {
		return !current, true
	}
	switch strings.ToLower(args[0]) {
	case "on", "true", "1":
		return true, true
	case "off", "false", "0":
		return false, true
	case "toggle":
		return !current, true
	default:
		return current, false
	}
}

func (s *session) handleDaylightCommandLocked(args []string) error {
	if !s.privateAllowed {
		return s.say("Private modules disabled: " + s.privateReason)
	}
	if s.visuals == nil {
		return s.say("Local Daylight unavailable.")
	}
	next, ok := parseOnOffArg(args, s.visuals.Daylight())
	if !ok {
		return s.say("Usage: .daylight [on|off]")
	}
	if err := s.setDaylightLocked(next); err != nil {
		return err
	}
	return s.say("Local Daylight " + onOffChat(next))
}

func (s *session) handleWeatherCommandLocked(args []string) error {
	if !s.privateAllowed {
		return s.say("Private modules disabled: " + s.privateReason)
	}
	if s.visuals == nil {
		return s.say("Clear Weather unavailable.")
	}
	next, ok := parseOnOffArg(args, s.visuals.ClearWeather())
	if !ok {
		return s.say("Usage: .weather [on|off]")
	}
	if err := s.setClearWeatherLocked(next); err != nil {
		return err
	}
	return s.say("Clear Weather " + onOffChat(next))
}

func (s *session) handleNightVisionCommandLocked(args []string) error {
	if !s.privateAllowed {
		return s.say("Private modules disabled: " + s.privateReason)
	}
	if s.hacks != nil {
		if mod, ok := s.hacks.Module("fullbright"); ok {
			next, valid := parseOnOffArg(args, mod.Enabled())
			if !valid {
				return s.say("Usage: .nightvision [on|off] (alias for Fullbright)")
			}
			if next == mod.Enabled() {
				return s.say("Fullbright is already " + onOffChat(next) + ".")
			}
			var shown hack.ShownError
			if err := s.hacks.SetEnabled("fullbright", next); !errors.As(err, &shown) {
				return err
			}
			return nil // the module already said why
		}
	}
	if s.visuals == nil {
		return s.say("Fullbright unavailable.")
	}
	next, ok := parseOnOffArg(args, s.visuals.NightVision())
	if !ok {
		return s.say("Usage: .nightvision [on|off]")
	}
	for _, pk := range s.visuals.SetNightVision(next, s.entityID) {
		if err := s.client.WritePacket(pk); err != nil {
			return err
		}
	}
	return s.say("Fullbright " + onOffChat(next))
}

func (s *session) handleCoordsCommandLocked(args []string) error {
	if !s.privateAllowed {
		return s.say("Private modules disabled: " + s.privateReason)
	}
	if len(args) > 0 && strings.EqualFold(args[0], "default") {
		if err := s.setCoordinatesLocked(nil); err != nil {
			return err
		}
		return s.say("Coordinates: world default")
	}
	cur, _ := s.mods.worldCoordinates.Value.(bool)
	if s.mods.coordinates != nil {
		cur = *s.mods.coordinates
	}
	next, ok := parseOnOffArg(args, cur)
	if !ok {
		return s.say("Usage: .coords [on|off|default]")
	}
	if err := s.setCoordinatesLocked(&next); err != nil {
		return err
	}
	return s.say("Coordinates " + onOffChat(next))
}

func (s *session) toggleDaylightLocked() error {
	if s.visuals == nil {
		return nil
	}
	next := !s.visuals.Daylight()
	if err := s.setDaylightLocked(next); err != nil {
		return err
	}
	return s.say("Local Daylight " + onOffChat(next))
}

func (s *session) toggleClearWeatherLocked() error {
	if s.visuals == nil {
		return nil
	}
	next := !s.visuals.ClearWeather()
	if err := s.setClearWeatherLocked(next); err != nil {
		return err
	}
	return s.say("Clear Weather " + onOffChat(next))
}

func (s *session) moduleCatalog() []ModuleInfo {
	s.mu.Lock()
	defer s.mu.Unlock()
	fav := func(id string) bool { return slices.Contains(s.favorites, id) }
	shown, _ := s.mods.worldCoordinates.Value.(bool)
	coordState := "World default (" + onOffLabel(shown) + ")"
	if s.mods.coordinates != nil {
		coordState = onOffLabel(*s.mods.coordinates)
	}
	xrayAvail := s.privateAllowed && s.hashed
	xrayReason := s.privateReason
	if s.privateAllowed && !s.hashed {
		xrayReason = "Server does not use block network ID hashes."
	}
	daylightOn, weatherOn := false, false
	if s.visuals != nil {
		daylightOn = s.visuals.Daylight()
		weatherOn = s.visuals.ClearWeather()
	}
	xrayFilter := s.currentFilter()
	items := []ModuleInfo{
		{
			ID: "xray", Name: "X-ray", Category: "Render",
			Description: "Draws color-coded 3D outlines + through-wall vein labels around ores, chests, or any searched block.",
			State:       onOffLabel(s.xray) + " (" + filterLabel(xrayFilter) + ")",
			Available:   xrayAvail, Reason: xrayReason, Favorite: fav("xray"), ProxyControlled: true, Command: ".xray",
			Controls: xrayControls(xrayFilter),
		},
		{
			ID: "daylight", Name: "Local Daylight", Category: "Render",
			Description: "Locks your client view to noon while preserving the Realm's real time.",
			State:       onOffLabel(daylightOn), Available: s.privateAllowed, Reason: s.privateReason, Favorite: fav("daylight"), ProxyControlled: true, Command: ".daylight",
		},
		{
			ID: "clear_weather", Name: "Clear Weather", Category: "Render",
			Description: "Hides rain and thunderstorms locally and restores upstream weather when off.",
			State:       onOffLabel(weatherOn), Available: s.privateAllowed, Reason: s.privateReason, Favorite: fav("clear_weather"), ProxyControlled: true, Command: ".weather",
		},
		{
			ID: "coordinates", Name: "Coordinates", Category: "Render",
			Description: "Shows your coordinates on screen. World default goes back to the setting of the world.",
			State:       coordState, Available: s.privateAllowed, Reason: s.privateReason, Favorite: fav("coordinates"), ProxyControlled: true, Command: ".coords",
		},
		{
			ID: "hud", Name: "Actionbar HUD", Category: "Render",
			Description: "Shows XYZ, heading, dimension, speed, measured latency, and active waypoint guidance.",
			State:       onOffLabel(s.hudEnabled), Available: s.privateAllowed, Reason: s.privateReason, Favorite: fav("hud"), ProxyControlled: true, Command: ".hud",
		},
	}
	if s.hacks != nil {
		items = append(items, hackModuleInfos(s.hacks.Infos(), true)...)
	}
	return items
}

func (s *session) formResponse(p *packet.ModalFormResponse) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	defer s.saveToolsLocked()
	m := &s.mods
	if id, ok := m.upstreamForms[p.FormID]; ok {
		delete(m.upstreamForms, p.FormID)
		p.FormID = id
		return s.server.WritePacket(p)
	}
	if p.FormID != m.menuID || len(m.menuActions) == 0 {
		return nil // Consumed or unsolicited response.
	}
	actions := m.menuActions
	reopen := m.activeMenu
	m.menuActions = nil
	if reason, cancelled := p.CancelReason.Value(); cancelled {
		if reason == packet.ModalFormCancelReasonUserBusy && m.retries > 0 && reopen != nil {
			// Bedrock can report busy while the player is still closing chat.
			formID := m.menuID
			time.AfterFunc(500*time.Millisecond, func() {
				_ = supervise.Run(s.log, "session.menu_reopen", func() error {
					s.mu.Lock()
					defer s.mu.Unlock()
					if m.menuID == formID && s.client.Context().Err() == nil {
						if err := reopen(m.retries - 1); err != nil {
							_ = s.client.Close()
						}
					}
					return nil
				})
			})
		}
		return nil
	}
	if raw, ok := p.ResponseData.Value(); ok {
		var index *int
		if err := json.Unmarshal(raw, &index); err == nil && index != nil && *index >= 0 && *index < len(actions) {
			return actions[*index]()
		}
	}
	return nil
}

func (s *session) clientView(pk packet.Packet) (packet.Packet, bool) {
	m := &s.mods
	switch p := pk.(type) {
	case *packet.ModalFormRequest:
		// Use one ID sequence for both sources so even equal server and local IDs stay distinct.
		m.formSequence++
		if m.upstreamForms == nil {
			m.upstreamForms = make(map[uint32]uint32)
		}
		m.upstreamForms[m.formSequence] = p.FormID
		p.FormID = m.formSequence
		return p, false
	case *packet.GameRulesChanged:
		if i := m.trackCoordinates(p.GameRules); i >= 0 && m.coordinates != nil {
			p.GameRules[i].Value = *m.coordinates
		}
		return p, false
	}
	if s.visuals != nil {
		return s.visuals.FilterServerPacket(pk)
	}
	return pk, false
}

func (m *modMenuState) trackCoordinates(rules []protocol.GameRule) int {
	for i, r := range rules {
		if _, ok := r.Value.(bool); ok && strings.EqualFold(r.Name, "showcoordinates") {
			m.worldCoordinates = r
			return i
		}
	}
	return -1
}

func (s *session) setCoordinatesLocked(value *bool) error {
	s.mods.coordinates = value
	rule := s.mods.worldCoordinates
	if value != nil {
		rule.Value = *value
	}
	return s.client.WritePacket(&packet.GameRulesChanged{GameRules: []protocol.GameRule{rule}})
}
