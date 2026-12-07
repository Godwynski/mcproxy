package mcstructure

import "testing"

func TestStackSizeOr64(t *testing.T) {
	for name, want := range map[string]int{
		"minecraft:stone":       64,
		"minecraft:oak_sign":    16,
		"minecraft:ender_pearl": 16,
		"minecraft:bed":         1,
		"minecraft:not_an_item": 64, // unknown falls back to a full stack
		"":                      64,
	} {
		if got := StackSizeOr64(name); got != want {
			t.Errorf("StackSizeOr64(%q) = %d, want %d", name, got, want)
		}
	}
}
