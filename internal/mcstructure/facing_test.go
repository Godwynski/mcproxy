package mcstructure

import (
	"fmt"
	"testing"
)

// Every row was read off a Bedrock 1.26.70 server on 2026-12-22: placed with that look and click, the
// block comes out in that state.
func TestPlacementTurnsBlocksLikeTheServer(t *testing.T) {
	const south, west, north, east = 0, 90, 180, -90 // player yaw
	dir := func(d string) map[string]any { return map[string]any{"minecraft:cardinal_direction": d} }
	six := func(f int) map[string]any { return map[string]any{"facing_direction": int32(f)} }
	num := func(k string, v int) map[string]any { return map[string]any{k: int32(v)} }
	for _, tc := range []struct {
		name  string
		state map[string]any
		yaw   float32
	}{
		{"chest", dir("north"), south}, {"furnace", dir("east"), west}, {"lectern", dir("south"), north}, {"fence_gate", dir("west"), east},
		{"unpowered_repeater", dir("north"), south}, {"unpowered_comparator", dir("east"), west},
		{"campfire", dir("north"), north}, {"campfire", dir("east"), east}, {"soul_campfire", dir("west"), west},
		{"anvil", dir("east"), south}, {"anvil", dir("south"), west}, {"anvil", dir("west"), north}, {"damaged_anvil", dir("north"), east},
		{"barrel", six(2), south}, {"dispenser", six(5), west},
		{"piston", six(2), north}, {"piston", six(5), east}, {"sticky_piston", six(3), south},
		{"observer", map[string]any{"minecraft:facing_direction": "north"}, north},
		{"observer", map[string]any{"minecraft:facing_direction": "west"}, west},
		{"trapdoor", num("direction", 0), west}, {"trapdoor", num("direction", 1), east}, {"iron_trapdoor", num("direction", 2), north}, {"trapdoor", num("direction", 3), south},
		{"standing_sign", num("ground_sign_direction", 0), north}, {"standing_sign", num("ground_sign_direction", 4), east}, {"standing_sign", num("ground_sign_direction", 8), south},
		{"lever", map[string]any{"lever_direction": "up_north_south"}, south}, {"lever", map[string]any{"lever_direction": "up_east_west"}, east},
	} {
		t.Run(fmt.Sprint(tc.name, tc.state), func(t *testing.T) {
			plan, ok := PlanPlacement(PlacedBlock{Pos: Pos{0, 65, 0}, Name: "minecraft:" + tc.name, States: tc.state},
				func(p Pos) (bool, string) { return p == Pos{0, 64, 0}, "minecraft:stone" }, false)
			if turn := int(plan.AimYaw-tc.yaw+720) % 360; !ok || !plan.HasAim || turn != 0 {
				t.Fatalf("plan %+v, want yaw %v", plan, tc.yaw)
			}
		})
	}
}

func TestPlacementHangsBlocksLikeTheServer(t *testing.T) {
	north, south, west, east := Pos{0, 65, -1}, Pos{0, 65, 1}, Pos{-1, 65, 0}, Pos{1, 65, 0}
	floor, ceiling := Pos{0, 64, 0}, Pos{0, 66, 0}
	for _, tc := range []struct {
		name  string
		key   string
		value any
		on    Pos
	}{
		{"torch", "torch_facing_direction", "north", north}, {"torch", "torch_facing_direction", "east", east}, {"torch", "torch_facing_direction", "top", floor},
		{"lever", "lever_direction", "north", south}, {"lever", "lever_direction", "east", west},
		{"lever", "lever_direction", "up_east_west", floor}, {"lever", "lever_direction", "down_north_south", ceiling},
		{"end_rod", "facing_direction", int32(2), north}, {"end_rod", "facing_direction", int32(5), east},
		{"end_rod", "facing_direction", int32(1), floor}, {"end_rod", "facing_direction", int32(0), ceiling},
		{"lightning_rod", "facing_direction", int32(2), south}, {"lightning_rod", "facing_direction", int32(1), floor},
		{"ladder", "facing_direction", int32(2), south}, {"stone_button", "facing_direction", int32(4), east},
		{"tripwire_hook", "direction", int32(0), north}, {"tripwire_hook", "direction", int32(1), east},
		{"tripwire_hook", "direction", int32(2), south}, {"tripwire_hook", "direction", int32(3), west},
		{"grindstone", "attachment", "standing", floor}, {"bell", "attachment", "hanging", ceiling},
	} {
		block := PlacedBlock{Pos: Pos{0, 65, 0}, Name: "minecraft:" + tc.name, States: map[string]any{tc.key: tc.value}}
		plan, ok := PlanPlacement(block, func(Pos) (bool, string) { return true, "minecraft:stone" }, false)
		if !ok || plan.Support != tc.on {
			t.Errorf("%s %v hangs on %v (ok %v), want %v", tc.name, tc.value, plan.Support, ok, tc.on)
		}
		if _, ok := PlanPlacement(block, func(p Pos) (bool, string) { return p != tc.on, "minecraft:stone" }, false); ok {
			t.Errorf("%s %v was placed without the block it hangs on", tc.name, tc.value)
		}
	}
}

func TestUpAndDownFacingBlocksNeedTheRightSpot(t *testing.T) {
	facing := func(name string, f int) PlacedBlock {
		return PlacedBlock{Pos: Pos{0, 65, 0}, Name: "minecraft:" + name, States: map[string]any{"facing_direction": int32(f)}}
	}
	over, under, beside, away := [3]float32{1.5, 68, 0.5}, [3]float32{1.5, 64, 0.5}, [3]float32{1.5, 66.62, 0.5}, [3]float32{4.5, 69, 0.5}
	for _, tc := range []struct {
		name  string
		block PlacedBlock
		eye   [3]float32
		want  bool
	}{
		{"up from above", facing("barrel", 1), over, true},
		{"up from beside", facing("barrel", 1), beside, false},
		{"up from far above", facing("barrel", 1), away, false},
		{"down from below", facing("dispenser", 0), under, true},
		{"down from above", facing("dispenser", 0), over, false},
		{"sideways from beside", facing("piston", 2), beside, true},
		{"sideways from above", facing("piston", 2), over, false},
		{"sideways from far above", facing("piston", 2), away, true},
		{"observers are the other way round", facing("observer", 0), over, true},
		{"an observer facing up", facing("observer", 1), over, false},
		{"other blocks do not care", facing("furnace", 1), beside, true},
		{"no facing in the plan", PlacedBlock{Name: "minecraft:barrel"}, over, true},
	} {
		if got := TurnsRight(tc.block, tc.eye); got != tc.want {
			t.Errorf("%s: %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestSupportCanBeRemovedOnlyFromBlocksThatStay(t *testing.T) {
	for name, want := range map[string]bool{"oak_stairs": true, "trapdoor": true, "chest": false, "torch": false, "lantern": false, "sand": false} {
		if got := SupportCanBeRemoved(PlacedBlock{Name: "minecraft:" + name}); got != want {
			t.Errorf("%s: %v, want %v", name, got, want)
		}
	}
}
