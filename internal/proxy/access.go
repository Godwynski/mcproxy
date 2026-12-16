package proxy

import (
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
			HackID: h.ID, Transient: h.Transient, Controls: h.Controls,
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
	onOff := func(v bool) string {
		if v {
			return "Saved: On"
		}
		return "Saved: Off"
	}
	coordState := "World default"
	if profile.Coordinates != nil {
		if *profile.Coordinates {
			coordState = "Saved: On"
		} else {
			coordState = "Saved: Off"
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
	return append([]ModuleInfo{
		{
			ID:              "xray",
			Name:            "X-ray",
			Category:        "Visibility",
			Description:     "Draws color-coded 3D wireframe outlines around ores, chests, or any searched block. " + xray.MiningLimitationNote,
			State:           "Off (Preset: " + presetLabel(preset) + ")",
			Available:       hasTarget,
			Reason:          targetReason,
			Favorite:        fav("xray"),
			ProxyControlled: true,
			Command:         ".xray",
		},
		{
			ID:              "daylight",
			Name:            "Local Daylight",
			Category:        "Visibility",
			Description:     "Locks your client view to noon while preserving the Realm's real time.",
			State:           onOff(profile.Daylight),
			Available:       hasTarget,
			Reason:          targetReason,
			Favorite:        fav("daylight"),
			ProxyControlled: true,
			Command:         ".daylight",
		},
		{
			ID:              "clear_weather",
			Name:            "Clear Weather",
			Category:        "Visibility",
			Description:     "Hides rain and thunderstorms locally and restores upstream weather when off.",
			State:           onOff(profile.ClearWeather),
			Available:       hasTarget,
			Reason:          targetReason,
			Favorite:        fav("clear_weather"),
			ProxyControlled: true,
			Command:         ".weather",
		},
		{
			ID:              "night_vision",
			Name:            "Night Vision (Experimental)",
			Category:        "Visibility",
			Description:     "Reversible client-only Night Vision that coexists with genuine potion effects.",
			State:           onOff(profile.NightVision),
			Available:       hasTarget,
			Reason:          targetReason,
			Favorite:        fav("night_vision"),
			ProxyControlled: true,
			Command:         ".nightvision",
		},
		{
			ID:              "coordinates",
			Name:            "Coordinates",
			Category:        "Navigation & HUD",
			Description:     "Client-side coordinate HUD toggle with Use world default restoration.",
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
			Category:        "Navigation & HUD",
			Description:     "Shows XYZ, heading, dimension, speed, measured latency, and active waypoint guidance.",
			State:           onOff(profile.HUD),
			Available:       hasTarget,
			Reason:          targetReason,
			Favorite:        fav("hud"),
			ProxyControlled: true,
			Command:         ".hud",
		},
		{
			ID:              "waypoints",
			Name:            "Waypoints & Death Log",
			Category:        "Navigation & HUD",
			Description:     "Per-world saved waypoints with bearing/distance and ephemeral last-death tracking.",
			State:           "Ready",
			Available:       hasTarget,
			Reason:          targetReason,
			Favorite:        fav("waypoints"),
			ProxyControlled: true,
			Command:         ".wp",
		},
		{
			ID:              "hostile_radar",
			Name:            "Nearby Hostiles",
			Category:        "Navigation & HUD",
			Description:     "Bounded local entity index reporting nearby hostile mobs and dropped items.",
			State:           "Passive",
			Available:       hasTarget,
			Reason:          targetReason,
			Favorite:        fav("hostile_radar"),
			ProxyControlled: true,
			Command:         ".mods",
		},
		{
			ID:              "addon_nofall",
			Name:            "NoFall (Survival Add-on)",
			Category:        "Realm Add-on",
			Description:     "Opt-in fall-only immunity managed by the Example Survival behavior pack.",
			State:           "Pack controlled",
			Available:       false,
			Reason:          "Managed inside the world via the Survival behavior pack (/example:menu or /example:reset).",
			Favorite:        false,
			ProxyControlled: false,
			Command:         "/example:menu",
		},
		{
			ID:              "addon_killaura",
			Name:            "Hostile Aura (Survival Add-on)",
			Category:        "Realm Add-on",
			Description:     "Opt-in hostile-mob-only aura managed by the Example Survival behavior pack.",
			State:           "Pack controlled",
			Available:       false,
			Reason:          "Managed inside the world via the Survival behavior pack (/example:menu or /example:reset).",
			Favorite:        false,
			ProxyControlled: false,
			Command:         "/example:menu",
		},
		{
			ID:              "addon_glide",
			Name:            "Bounded Glide (Survival Add-on)",
			Category:        "Realm Add-on",
			Description:     "Opt-in Survival flight alternative (16b AGL cap, Sneak cancel). Native Survival hover is unsupported on retail Realms.",
			State:           "Pack controlled",
			Available:       false,
			Reason:          "Managed inside the world via the Survival behavior pack (/example:menu or /example:reset).",
			Favorite:        false,
			ProxyControlled: false,
			Command:         "/example:menu",
		},
	}, hacks...)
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
