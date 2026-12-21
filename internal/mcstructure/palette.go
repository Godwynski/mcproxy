package mcstructure

import (
	"sync"

	"mcproxy/internal/xray"

	"github.com/helix-bedrock/helix-data/data"
)

var vanillaStackSizes = sync.OnceValue(func() map[string]int {
	items, err := data.Items()
	if err != nil {
		return nil
	}
	index := make(map[string]int, len(items))
	for _, item := range items {
		index[item.Name] = item.MaxStack
	}
	return index
})

// VanillaStackSize returns a known limit for a vanilla item on the bundled Bedrock version.
func VanillaStackSize(name string) int {
	return vanillaStackSizes()[name]
}

// VanillaState identifies a known vanilla Bedrock block hash. Returned properties are read-only.
func VanillaState(id uint32) (name string, properties map[string]any, found bool) {
	state, ok := xray.VanillaBlockStates()[id]
	return state.Name, state.Properties, ok
}
