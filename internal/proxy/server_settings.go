package proxy

import (
	"github.com/sandertv/gophertunnel/minecraft"
	"github.com/sandertv/gophertunnel/minecraft/resource"
)

// serverSettingsAttrs lists what a server tells every client at join that decides which packet
// tricks can work there: the world seed, its server-authoritative movement settings and the
// resource packs it sends (an add-on world usually ships one). Logged once per session, so a
// normal join reveals a Realm's settings without testing anything on it.
func serverSettingsAttrs(gd minecraft.GameData, packs []*resource.Pack) []any {
	names := make([]string, 0, len(packs))
	for _, p := range packs {
		names = append(names, p.Name()+" "+p.Version())
	}
	return []any{
		"seed", gd.WorldSeed,
		"rewind_ticks", gd.PlayerMovementSettings.RewindHistorySize,
		"server_block_breaking", gd.PlayerMovementSettings.ServerAuthoritativeBlockBreaking,
		"resource_packs", names,
	}
}
