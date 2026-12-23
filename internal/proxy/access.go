package proxy

import (
	"maps"
	"slices"
	"strings"

	"mcproxy/internal/config"
	"mcproxy/internal/hack"
	"mcproxy/internal/xray"

	"github.com/sandertv/gophertunnel/minecraft/protocol/login"
)

// ModuleInfo describes a module's stable identifier, category, live state, and availability.
// Shared by the in-game .mods Bedrock form menu and the World Launcher web catalog.
type ModuleInfo struct {
	ID              string `json:"id"`
	Name            string `json:"name"`
	Category        string `json:"category"`
	Description     string `json:"description"`
	State           string `json:"state"`
	Available       bool   `json:"available"`
	Reason          string `json:"reason,omitempty"`
	Favorite        bool   `json:"favorite"`
	ProxyControlled bool   `json:"proxy_controlled"`
	Command         string `json:"command,omitempty"`
	// Settings maps a hack module's setting IDs to their current values.
	Settings map[string]string `json:"settings,omitempty"`
	// HackID and Controls let the launcher toggle and tune hack modules directly.
	HackID    string         `json:"hack_id,omitempty"`
	Transient bool           `json:"transient,omitempty"`
	Service   bool           `json:"service,omitempty"`
	Controls  []hack.Control `json:"controls,omitempty"`
}

// hackModuleInfos converts hack module snapshots into catalog entries. When configurable is
// false (no live session and no persisted hacks path), states say "Join to use".
func hackModuleInfos(infos []hack.Info, configurable bool) []ModuleInfo {
	items := make([]ModuleInfo, 0, len(infos))
	for _, h := range infos {
		state := "Off"
		if h.Enabled {
			state = "On"
		}
		if !configurable {
			state = "Join to use"
		}
		items = append(items, ModuleInfo{
			ID: "hack_" + h.ID, Name: h.Name, Category: "Hacks · " + h.Category, Description: h.Description,
			State: state, Available: true, ProxyControlled: true, Command: ".t " + h.ID, Settings: h.Settings,
			HackID: h.ID, Transient: h.Transient, Service: h.Service, Controls: h.Controls,
		})
	}
	return items
}

// evaluatePrivateAccess checks whether private/world-scoped modules should be enabled
// for a session based on the target binding and local vs. upstream player identities.
// A missing identity or target mismatch disables private modules while preserving plain passthrough.
func evaluatePrivateAccess(authenticated bool, clientID, serverID login.IdentityData, target Target) (bool, string) {
	if strings.TrimSpace(target.ID) == "" {
		return false, "Target has no stable world or Realm ID."
	}
	clientName := strings.TrimSpace(clientID.DisplayName)
	clientXUID := strings.TrimSpace(clientID.XUID)
	serverName := strings.TrimSpace(serverID.DisplayName)
	serverXUID := strings.TrimSpace(serverID.XUID)

	if clientName == "" && clientXUID == "" {
		return false, "Unauthenticated or unidentified local client."
	}
	if authenticated || target.IsRealm {
		if serverXUID != "" {
			if clientXUID == "" {
				return false, "Local client XUID is missing for an authenticated target."
			}
			if !strings.EqualFold(clientXUID, serverXUID) {
				return false, "Local client account does not match the proxy's signed-in Xbox account."
			}
			return true, ""
		}
		if serverName != "" && clientName != "" && !strings.EqualFold(clientName, serverName) {
			return false, "Local client identity does not match the upstream account."
		}
		if serverName == "" && serverXUID == "" {
			return false, "Upstream account identity could not be verified."
		}
		return true, ""
	}
	// Offline / direct server mode: reject explicit identity mismatch if both sides provide one.
	if clientXUID != "" && serverXUID != "" && !strings.EqualFold(clientXUID, serverXUID) {
		return false, "Local client XUID does not match the upstream session."
	}
	if clientName != "" && serverName != "" && !strings.EqualFold(clientName, serverName) {
		return false, "Local client identity does not match the upstream session."
	}
	return true, ""
}

// DefaultModuleCatalog evaluates the module catalog for a target and saved profile
// when no live gameplay session is connected (used by World Launcher).
func DefaultModuleCatalog(target Target, profile config.WorldProfile) []ModuleInfo {
	return moduleCatalogWithHacks(target, profile, hackModuleInfos(hack.DefaultInfos(), false))
}

func moduleCatalogWithHacks(target Target, profile config.WorldProfile, hacks []ModuleInfo) []ModuleInfo {
	hasTarget := strings.TrimSpace(target.ID) != ""
	fav := func(id string) bool { return slices.Contains(profile.Favorites, id) }
	coordState := "World default"
	if profile.Coordinates != nil {
		if *profile.Coordinates {
			coordState = "On"
		} else {
			coordState = "Off"
		}
	}
	preset := profile.XrayPreset
	if preset == "" {
		preset = xray.PresetAll
	}
	targetReason := ""
	if !hasTarget {
		targetReason = "Select a Realm or server target first."
	}
	xrayFilter, _ := xray.NewFilter(xray.Config{Preset: preset, SelectedOres: profile.XrayOres})
	return append([]ModuleInfo{
		{
			ID:              "xray",
			Name:            "X-ray",
			Category:        "Render",
			Description:     "Draws color-coded 3D outlines around ores, chests, or any searched block.",
			State:           onOffLabel(profile.Xray) + " (" + filterLabel(xrayFilter) + ")",
			Available:       hasTarget,
			Reason:          targetReason,
			Favorite:        fav("xray"),
			ProxyControlled: true,
			Command:         ".xray",
			Controls:        xrayControls(xrayFilter),
		},
		{
			ID:              "daylight",
			Name:            "Local Daylight",
			Category:        "Render",
			Description:     "Locks your client view to noon while preserving the Realm's real time.",
			State:           onOffLabel(profile.Daylight),
			Available:       hasTarget,
			Reason:          targetReason,
			Favorite:        fav("daylight"),
			ProxyControlled: true,
			Command:         ".daylight",
		},
		{
			ID:              "clear_weather",
			Name:            "Clear Weather",
			Category:        "Render",
			Description:     "Hides rain and thunderstorms locally and restores upstream weather when off.",
			State:           onOffLabel(profile.ClearWeather),
			Available:       hasTarget,
			Reason:          targetReason,
			Favorite:        fav("clear_weather"),
			ProxyControlled: true,
			Command:         ".weather",
		},
		{
			ID:              "coordinates",
			Name:            "Coordinates",
			Category:        "Render",
			Description:     "Shows your coordinates on screen. World default goes back to the setting of the world.",
			State:           coordState,
			Available:       hasTarget,
			Reason:          targetReason,
			Favorite:        fav("coordinates"),
			ProxyControlled: true,
			Command:         ".coords",
		},
		{
			ID:              "hud",
			Name:            "Actionbar HUD",
			Category:        "Render",
			Description:     "Shows XYZ, heading, dimension, speed, measured latency, and active waypoint guidance.",
			State:           onOffLabel(profile.HUD),
			Available:       hasTarget,
			Reason:          targetReason,
			Favorite:        fav("hud"),
			ProxyControlled: true,
			Command:         ".hud",
		},
	}, hacks...)
}

func xrayControls(filter *xray.Filter) []hack.Control {
	preset := xray.PresetAll
	search := ""
	var selected map[string]bool
	if filter != nil {
		cfg := filter.Config()
		preset = cfg.Preset
		search = filter.SearchBlock()
		selected = filter.SelectedOres()
		if preset == xray.PresetCustom && search == "" {
			anyOre := false
			for _, on := range selected {
				if on {
					anyOre = true
					break
				}
			}
			if !anyOre {
				preset = "storage"
			}
		}
	}
	controls := []hack.Control{
		{ID: "preset", Name: "Preset", Type: "enum", Value: preset, Options: []string{xray.PresetAll, xray.PresetOverworld, xray.PresetNether, "storage", xray.PresetCustom}},
		{ID: "search", Name: "Search Block", Type: "text", Value: search},
	}
	for _, g := range xray.Catalog() {
		val := "false"
		if selected[g.ID] {
			val = "true"
		}
		controls = append(controls, hack.Control{
			ID:    "ore_" + g.ID,
			Name:  g.Label,
			Type:  "bool",
			Value: val,
			Group: "Ores",
		})
	}
	return controls
}

// filterLabel names what X-ray frames right now.
func filterLabel(f *xray.Filter) string {
	if f == nil {
		return presetLabel(xray.PresetAll)
	}
	if block := f.SearchBlock(); block != "" {
		return "Search: " + block
	}
	if f.Config().Preset == xray.PresetCustom && !slices.Contains(slices.Collect(maps.Values(f.SelectedOres())), true) {
		return "Storage"
	}
	return presetLabel(f.Config().Preset)
}

func presetLabel(id string) string {
	switch id {
	case xray.PresetAll:
		return "All ores"
	case xray.PresetOverworld:
		return "Overworld"
	case xray.PresetNether:
		return "Nether"
	case xray.PresetCustom:
		return "Custom"
	default:
		return id
	}
}
