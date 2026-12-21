package proxy

import (
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"mcproxy/internal/config"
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

func onOffLabel(enabled bool) string {
	if enabled {
		return "On"
	}
	return "Off"
}

func (s *session) sendMenuLocked(title, content string, buttons []formButton, actions []func() error, reopen func(retries int) error, retries int) error {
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
		active = append(active, "X-ray ("+presetLabel(s.currentFilter().Config().Preset)+")")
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
		content = "Target: " + s.target.Name + "\n" + content
	}
	if !s.privateAllowed {
		content += "\nPrivate modules disabled: " + s.privateReason
		add("Panic · Turn Everything Off", s.panicLocked)
		return s.sendMenuLocked("World Mods", content, buttons, actions, s.openModsLocked, retries)
	}

	if s.hacks != nil {
		add("Modules · Combat, Movement, Render, World", func() error { return s.hacks.OpenGUI(0) })
	}
	add("Render & X-ray · Ores, Daylight, Weather", func() error { return s.openVisibilityMenuLocked(0) })
	add("Navigation & HUD · Coords, Waypoints", func() error { return s.openNavigationMenuLocked(0) })
	if s.hacks != nil {
		add("Presets · Save / Load Module Sets", func() error { return s.openPresetsMenuLocked(0) })
	}
	add("Panic · Turn Everything Off", s.panicLocked)

	return s.sendMenuLocked("World Mods", content, buttons, actions, s.openModsLocked, retries)
}

func (s *session) openPresetsMenuLocked(retries int) error {
	var buttons []formButton
	var actions []func() error
	add := func(label string, fn func() error) {
		buttons = append(buttons, formButton{Text: label})
		actions = append(actions, fn)
	}
	names, _ := s.hacks.ListPresets()
	content := "Load a saved preset (includes modules and world render tools)."
	if len(names) == 0 {
		content = "No presets saved yet. Use .preset save <name> or Modules → Presets in the web UI."
	}
	for _, n := range names {
		presetName := n
		add("Load · "+presetName, func() error {
			_, world, err := s.hacks.LoadPresetWithWorld(presetName)
			if err != nil {
				return s.say("Preset error: " + err.Error())
			}
			_ = s.applyWorldPresetStateLocked(world)
			return s.say("Loaded preset " + presetName + ".")
		})
	}
	add("← Back", func() error { return s.openModsLocked(0) })
	return s.sendMenuLocked("mcproxy · Presets", content, buttons, actions, s.openPresetsMenuLocked, retries)
}

func (s *session) openVisibilityMenuLocked(retries int) error {
	var buttons []formButton
	var actions []func() error
	add := func(label string, fn func() error) {
		buttons = append(buttons, formButton{Text: label})
		actions = append(actions, fn)
	}

	content := "Visibility controls for this session."
	if s.hashed {
		cfg := s.currentFilter().Config()
		add("X-ray · "+onOffLabel(s.xray)+" ("+presetLabel(cfg.Preset)+")", s.toggleXrayLocked)
		add("X-ray Presets · "+presetLabel(cfg.Preset), func() error { return s.openXrayPresetsMenuLocked(0) })
	} else {
		content += "\nX-ray is unavailable: server does not use block network ID hashes."
	}

	if s.visuals != nil {
		add("Local Daylight · "+onOffLabel(s.visuals.Daylight()), s.toggleDaylightLocked)
		add("Clear Weather · "+onOffLabel(s.visuals.ClearWeather()), s.toggleClearWeatherLocked)
	}
	add("← Back", func() error { return s.openModsLocked(0) })

	return s.sendMenuLocked("World Mods · Visibility", content, buttons, actions, s.openVisibilityMenuLocked, retries)
}

func (s *session) openXrayPresetsMenuLocked(retries int) error {
	var buttons []formButton
	var actions []func() error
	add := func(label string, fn func() error) {
		buttons = append(buttons, formButton{Text: label})
		actions = append(actions, fn)
	}
	cur := s.currentFilter().Config().Preset
	content := "Choose an ore preset or customize individual ores."
	for _, p := range xray.Presets() {
		id := p.ID
		mark := ""
		if cur == id {
			mark = " ✓"
		}
		add(p.Label+mark, func() error { return s.setXrayPresetLocked(id) })
	}
	add("Storage Only (chests, barrels, shulkers)", func() error { return s.handleXrayCommandLocked([]string{"storage"}) })
	add("Custom Ore Toggles", func() error { return s.openXrayOresMenuLocked(0) })
	add("← Back", func() error { return s.openVisibilityMenuLocked(0) })
	return s.sendMenuLocked("World Mods · X-ray Presets", content, buttons, actions, s.openXrayPresetsMenuLocked, retries)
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
		add(label+" · "+onOffLabel(on), func() error {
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
	add("← Back", func() error { return s.openXrayPresetsMenuLocked(0) })
	return s.sendMenuLocked("World Mods · Select Ores", "Toggle individual ores to outline while X-ray is on.", buttons, actions, s.openXrayOresMenuLocked, retries)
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
			lines = append(lines, fmt.Sprintf("Position: %d, %d, %d (%s · %s)",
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
	add("Coordinates · "+coordinatesLabel, func() error {
		next := !shown
		return s.setCoordinatesLocked(&next)
	})
	if s.mods.coordinates != nil {
		add("Coordinates · Use world default", func() error { return s.setCoordinatesLocked(nil) })
	}
	add("Actionbar HUD · "+onOffLabel(s.hudEnabled), func() error { return s.setHUDLocked(!s.hudEnabled) })
	if s.waypoints != nil && s.target.ID != "" {
		add("Waypoints · Select / Manage", func() error { return s.openWaypointsMenuLocked(0) })
	}
	add("Print Position & Converted Coords", s.reportPositionLocked)
	add("← Back", func() error { return s.openModsLocked(0) })

	return s.sendMenuLocked("World Mods · Navigation", content, buttons, actions, s.openNavigationMenuLocked, retries)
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
		add("Clear Active Waypoint ("+s.selectedWP.Name+")", func() error {
			s.selectedWP = nil
			if err := s.syncBeaconsLocked(); err != nil {
				return err
			}
			return s.say("Cleared active waypoint.")
		})
	}
	for _, wp := range wps {
		w := wp
		label := fmt.Sprintf("%s · %d, %d, %d (%s)", w.Name, int(math.Floor(float64(w.X))), int(math.Floor(float64(w.Y))), int(math.Floor(float64(w.Z))), nav.DimensionTag(w.Dimension))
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
	add("← Back", func() error { return s.openNavigationMenuLocked(0) })
	return s.sendMenuLocked("World Mods · Waypoints", content, buttons, actions, func(n int) error {
		return s.openWaypointListLocked(wps, elsewhere, n)
	}, retries)
}

func (s *session) openProfilesMenuLocked(retries int) error {
	var buttons []formButton
	var actions []func() error
	add := func(label string, fn func() error) {
		buttons = append(buttons, formButton{Text: label})
		actions = append(actions, fn)
	}
	content := "Profile scope: " + s.target.ID + "\nSession toggles stay separate from saved preferences until saved."
	if s.profiles == nil {
		content += "\nProfile persistence is not configured."
	} else {
		if s.profiles.Has(s.target.ID) {
			content += "\nSaved profile exists for this world."
		} else {
			content += "\nNo saved profile yet for this world."
		}
		add("Save Session to World Profile", s.saveProfileLocked)
		if s.profiles.Has(s.target.ID) {
			add("Apply Saved Profile to Session", s.applyProfileLocked)
		}
	}
	add("Reset Session Overrides", s.panicLocked)
	add("← Back", func() error { return s.openModsLocked(0) })
	return s.sendMenuLocked("World Mods · Profiles", content, buttons, actions, s.openProfilesMenuLocked, retries)
}

func (s *session) openAddonMenuLocked(retries int) error {
	var buttons []formButton
	var actions []func() error
	add := func(label string, fn func() error) {
		buttons = append(buttons, formButton{Text: label})
		actions = append(actions, fn)
	}
	content := "Survival gameplay abilities (NoFall, Hostile Aura, Bounded Glide) are managed by the Example Survival behavior pack, not the proxy.\n\n" +
		"• Open pack menu: /example:menu (or /scriptevent example:menu)\n" +
		"• Reset Abilities: /example:reset (or /scriptevent example:reset)\n\n" +
		"Proxy .panic only restores local visual/HUD overrides."
	add("Remind Me of Add-on Commands in Chat", func() error {
		return s.say("Survival Add-on: /example:menu to toggle NoFall/Hostile Aura/Glide · /example:reset to Reset Abilities.")
	})
	add("← Back", func() error { return s.openModsLocked(0) })
	return s.sendMenuLocked("World Mods · Realm Add-on", content, buttons, actions, s.openAddonMenuLocked, retries)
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
	for _, pk := range s.visuals.SetDaylight(next) {
		if err := s.client.WritePacket(pk); err != nil {
			return err
		}
	}
	return s.say("Local Daylight " + onOffLabel(next))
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
	for _, pk := range s.visuals.SetClearWeather(next) {
		if err := s.client.WritePacket(pk); err != nil {
			return err
		}
	}
	return s.say("Clear Weather " + onOffLabel(next))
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
			return s.hacks.SetEnabled("fullbright", next)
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
	return s.say("Night Vision (client-only) " + onOffLabel(next))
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
	return s.say("Coordinates " + onOffLabel(next))
}

func (s *session) handleProfileCommandLocked(args []string) error {
	if !s.privateAllowed {
		return s.say("Private modules disabled: " + s.privateReason)
	}
	if len(args) == 0 {
		return s.say("Usage: .profile save | apply")
	}
	switch strings.ToLower(args[0]) {
	case "save":
		return s.saveProfileLocked()
	case "apply", "load":
		return s.applyProfileLocked()
	default:
		return s.say("Usage: .profile save | apply")
	}
}

func (s *session) toggleDaylightLocked() error {
	if s.visuals == nil {
		return nil
	}
	next := !s.visuals.Daylight()
	for _, pk := range s.visuals.SetDaylight(next) {
		if err := s.client.WritePacket(pk); err != nil {
			return err
		}
	}
	return s.say("Local Daylight " + onOffLabel(next))
}

func (s *session) toggleClearWeatherLocked() error {
	if s.visuals == nil {
		return nil
	}
	next := !s.visuals.ClearWeather()
	for _, pk := range s.visuals.SetClearWeather(next) {
		if err := s.client.WritePacket(pk); err != nil {
			return err
		}
	}
	return s.say("Clear Weather " + onOffLabel(next))
}

func (s *session) toggleNightVisionLocked() error {
	if s.visuals == nil {
		return nil
	}
	next := !s.visuals.NightVision()
	for _, pk := range s.visuals.SetNightVision(next, s.entityID) {
		if err := s.client.WritePacket(pk); err != nil {
			return err
		}
	}
	return s.say("Night Vision (client-only) " + onOffLabel(next))
}

func (s *session) saveProfileLocked() error {
	if s.profiles == nil || s.target.ID == "" {
		return s.say("Profile store unavailable.")
	}
	cfg := s.currentFilter().Config()
	prof := config.WorldProfile{
		XrayPreset:  cfg.Preset,
		XrayOres:    cfg.SelectedOres,
		XrayStyle:   s.currentXrayStyleLocked(),
		Coordinates: s.mods.coordinates,
		HUD:         s.hudEnabled,
		Favorites:   s.favorites,
	}
	if s.visuals != nil {
		prof.Daylight = s.visuals.Daylight()
		prof.ClearWeather = s.visuals.ClearWeather()
		prof.NightVision = s.visuals.NightVision()
	}
	if err := s.profiles.Save(s.target.ID, prof); err != nil {
		return s.say("Could not save profile: " + err.Error())
	}
	return s.say("Saved preferences for " + s.target.ID + ".")
}

func (s *session) applyProfileLocked() error {
	if s.profiles == nil || s.target.ID == "" {
		return s.say("Profile store unavailable.")
	}
	prof := s.profiles.Get(s.target.ID)
	s.xrayStyle = prof.XrayStyleOrDefault()
	if f, err := xray.NewFilter(xray.Config{
		Preset:       prof.XrayPreset,
		SelectedOres: prof.XrayOres,
	}); err == nil {
		s.xrayFilter = f
		if s.xray {
			if err := s.syncOutlinesLocked(true); err != nil {
				return err
			}
		}
	}
	s.favorites = append([]string(nil), prof.Favorites...)
	if err := s.setCoordinatesLocked(prof.Coordinates); err != nil {
		return err
	}
	if s.visuals != nil {
		for _, pk := range s.visuals.SetDaylight(prof.Daylight) {
			if err := s.client.WritePacket(pk); err != nil {
				return err
			}
		}
		for _, pk := range s.visuals.SetClearWeather(prof.ClearWeather) {
			if err := s.client.WritePacket(pk); err != nil {
				return err
			}
		}
		for _, pk := range s.visuals.SetNightVision(prof.NightVision, s.entityID) {
			if err := s.client.WritePacket(pk); err != nil {
				return err
			}
		}
	}
	if prof.HUD != s.hudEnabled {
		if err := s.setHUDLocked(prof.HUD); err != nil {
			return err
		}
	}
	return s.say("Applied saved profile for " + s.target.ID + ".")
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
	xrayCfg := xrayFilter.Config()
	xrayLabel := presetLabel(xrayCfg.Preset)
	if sb := xrayFilter.SearchBlock(); sb != "" {
		xrayLabel = "Search: " + sb
	}
	items := []ModuleInfo{
		{
			ID: "xray", Name: "X-ray", Category: "Render",
			Description: "Draws color-coded 3D outlines + through-wall vein labels around ores, chests, or any searched block.",
			State:       onOffLabel(s.xray) + " (" + xrayLabel + ")",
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

func isWorldModuleID(id string) bool {
	switch strings.ToLower(strings.TrimSpace(id)) {
	case "xray", "daylight", "clear_weather", "coordinates", "hud":
		return true
	}
	return false
}

func (s *session) setWorldModuleEnabled(id string, on bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.privateAllowed {
		return fmt.Errorf("private modules disabled: %s", s.privateReason)
	}
	switch strings.ToLower(strings.TrimSpace(id)) {
	case "xray":
		if s.xray == on {
			return nil
		}
		return s.toggleXrayLocked()
	case "daylight":
		if s.visuals == nil {
			return fmt.Errorf("Local Daylight unavailable")
		}
		for _, pk := range s.visuals.SetDaylight(on) {
			if err := s.client.WritePacket(pk); err != nil {
				return err
			}
		}
		return nil
	case "clear_weather":
		if s.visuals == nil {
			return fmt.Errorf("Clear Weather unavailable")
		}
		for _, pk := range s.visuals.SetClearWeather(on) {
			if err := s.client.WritePacket(pk); err != nil {
				return err
			}
		}
		return nil
	case "coordinates":
		v := on
		return s.setCoordinatesLocked(&v)
	case "hud":
		return s.setHUDLocked(on)
	default:
		return fmt.Errorf("unknown world module %q", id)
	}
}

func (s *session) setWorldModuleSetting(id, setting, value string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.privateAllowed {
		return fmt.Errorf("private modules disabled: %s", s.privateReason)
	}
	if !strings.EqualFold(strings.TrimSpace(id), "xray") {
		return fmt.Errorf("%s has no setting %q", id, setting)
	}
	if !s.hashed {
		return fmt.Errorf("X-ray requires hashed block network IDs")
	}
	key := strings.ToLower(strings.TrimSpace(setting))
	val := strings.TrimSpace(value)
	switch {
	case key == "preset":
		if strings.EqualFold(val, "storage") {
			return s.handleXrayCommandLocked([]string{"storage"})
		}
		return s.setXrayPresetLocked(strings.ToLower(val))
	case key == "search":
		if val == "" {
			return s.handleXrayCommandLocked([]string{"search"})
		}
		return s.handleXrayCommandLocked([]string{"search", val})
	case strings.HasPrefix(key, "ore_"):
		oreID := strings.TrimPrefix(key, "ore_")
		on := strings.EqualFold(val, "true") || val == "1" || strings.EqualFold(val, "on")
		next := s.currentFilter().SelectedOres()
		next[oreID] = on
		f, err := xray.NewFilter(xray.Config{Preset: xray.PresetCustom, SelectedOres: next})
		if err != nil {
			return err
		}
		s.xrayFilter = f
		if s.xray {
			return s.syncOutlinesLocked(true)
		}
		return nil
	default:
		return fmt.Errorf("X-ray has no setting %q", setting)
	}
}

func (s *session) worldPresetState() map[string]bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	m := map[string]bool{
		"xray": s.xray,
		"hud":  s.hudEnabled,
	}
	if s.visuals != nil {
		m["daylight"] = s.visuals.Daylight()
		m["clear_weather"] = s.visuals.ClearWeather()
	}
	if s.mods.coordinates != nil {
		m["coordinates"] = *s.mods.coordinates
	}
	return m
}

func (s *session) applyWorldPresetStateLocked(world map[string]bool) error {
	if len(world) == 0 || !s.privateAllowed {
		return nil
	}
	if on, ok := world["xray"]; ok && s.hashed && s.xray != on {
		_ = s.toggleXrayLocked()
	}
	if s.visuals != nil {
		if on, ok := world["daylight"]; ok && s.visuals.Daylight() != on {
			for _, pk := range s.visuals.SetDaylight(on) {
				_ = s.client.WritePacket(pk)
			}
		}
		if on, ok := world["clear_weather"]; ok && s.visuals.ClearWeather() != on {
			for _, pk := range s.visuals.SetClearWeather(on) {
				_ = s.client.WritePacket(pk)
			}
		}
	}
	if on, ok := world["coordinates"]; ok {
		v := on
		_ = s.setCoordinatesLocked(&v)
	}
	if on, ok := world["hud"]; ok && s.hudEnabled != on {
		_ = s.setHUDLocked(on)
	}
	return nil
}

func (s *session) applyWorldPresetState(world map[string]bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.applyWorldPresetStateLocked(world)
}

func (s *session) formResponse(p *packet.ModalFormResponse) error {
	s.mu.Lock()
	defer s.mu.Unlock()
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
