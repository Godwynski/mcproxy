package mcstructure

import (
	"sync"

	"github.com/helix-bedrock/helix-data/blockstate"
	"github.com/helix-bedrock/helix-data/data"
)

var vanillaStates = sync.OnceValue(func() map[uint32]blockstate.State {
	states, err := data.BlockStates()
	if err != nil {
		return nil
	}
	index := make(map[uint32]blockstate.State, len(states))
	for _, entry := range states {
		id, err := blockstate.NetworkHash(entry.State)
		if err == nil {
			index[id] = entry.State
		}
	}
	return index
})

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
	state, ok := vanillaStates()[id]
	return state.Name, state.Properties, ok
}
