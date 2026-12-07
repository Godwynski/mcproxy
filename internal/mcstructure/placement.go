package mcstructure

import "strings"

// PlacementPlan describes how to place one blueprint block against an existing solid support block
// using survival Bedrock UseItemActionClickBlock mechanics.
type PlacementPlan struct {
	Target    Pos
	Support   Pos
	Face      int32
	Clicked   [3]float32
	NeedSneak bool
	HasAim    bool
	AimYaw    float32
	AimPitch  float32
	Priority  int
}

type supportCandidate struct {
	dx, dy, dz int32
	face       int32
	clicked    [3]float32
	basePrio   int
}

// Cardinal neighbor offsets from target block -> supporting block and corresponding Bedrock click face.
// Ordered bottom-up first (click top of block below -> face 1), then side walls, then ceiling.
var neighborCandidates = [6]supportCandidate{
	{dx: 0, dy: -1, dz: 0, face: 1, clicked: [3]float32{0.5, 1.0, 0.5}, basePrio: 0},
	{dx: 0, dy: 0, dz: 1, face: 2, clicked: [3]float32{0.5, 0.5, 0.0}, basePrio: 1},
	{dx: 0, dy: 0, dz: -1, face: 3, clicked: [3]float32{0.5, 0.5, 1.0}, basePrio: 1},
	{dx: 1, dy: 0, dz: 0, face: 4, clicked: [3]float32{0.0, 0.5, 0.5}, basePrio: 1},
	{dx: -1, dy: 0, dz: 0, face: 5, clicked: [3]float32{1.0, 0.5, 0.5}, basePrio: 1},
	{dx: 0, dy: 1, dz: 0, face: 0, clicked: [3]float32{0.5, 0.0, 0.5}, basePrio: 2},
}

// PlanPlacement finds a valid survival support block, click face, hit coordinates, sneak requirement,
// and optional silent packet aim for placing target.
func PlanPlacement(target PlacedBlock, supportAt func(Pos) (solid bool, blockName string), doubleStep bool) (PlacementPlan, bool) {
	return PlanPlacementWhere(target, supportAt, doubleStep, nil)
}

// PlanPlacementWhere evaluates click constraints before choosing between supporting faces.
func PlanPlacementWhere(target PlacedBlock, supportAt func(Pos) (solid bool, blockName string), doubleStep bool, allowed func(PlacementPlan) bool) (PlacementPlan, bool) {
	if doubleStep {
		for _, face := range []int32{1, 0} {
			plan := PlacementPlan{
				Target:   target.Pos,
				Support:  target.Pos,
				Face:     face,
				Clicked:  [3]float32{0.5, 0.5, 0.5},
				Priority: 0,
			}
			if allowed == nil || allowed(plan) {
				return plan, true
			}
		}
		return PlacementPlan{}, false
	}
	if supportAt == nil {
		return PlacementPlan{}, false
	}

	base := strings.TrimPrefix(normalizeBlockName(target.Name), "minecraft:")
	reqFace := requiredSupportFace(base, target.States)
	wantHalf := desiredVerticalHalf(base, target.States)
	wantAxis := stateString(target.States, "pillar_axis", "")
	hasAim, aimYaw, aimPitch := desiredAim(base, target.States)

	var best PlacementPlan
	bestFound := false

	for _, c := range neighborCandidates {
		if (reqFace >= 0 && c.face != reqFace) || (wantAxis != "" && !faceMatchesAxis(c.face, wantAxis)) {
			continue
		}
		clicked := c.clicked
		if wantHalf != 0 {
			if wantHalf > 0 { // top half wanted
				if c.face == 1 {
					continue
				}
				if c.face >= 2 && c.face <= 5 {
					clicked[1] = 0.85
				}
			} else { // bottom half wanted
				if c.face == 0 {
					continue
				}
				if c.face >= 2 && c.face <= 5 {
					clicked[1] = 0.15
				}
			}
		}

		supPos := Pos{X: target.Pos.X + c.dx, Y: target.Pos.Y + c.dy, Z: target.Pos.Z + c.dz}
		solid, supName := supportAt(supPos)
		if !solid {
			continue
		}

		prio := c.basePrio
		if !bestFound || prio < best.Priority {
			plan := PlacementPlan{
				Target:    target.Pos,
				Support:   supPos,
				Face:      c.face,
				Clicked:   clicked,
				NeedSneak: IsInteractiveBlock(supName),
				HasAim:    hasAim,
				AimYaw:    aimYaw,
				AimPitch:  aimPitch,
				Priority:  prio,
			}
			if allowed != nil && !allowed(plan) {
				continue
			}
			best = plan
			bestFound = true
		}
	}

	return best, bestFound
}

// PlanAirPlacement plans placing target with no neighbour to click: it clicks the empty target cell
// itself, which the server fills in place (the same packet as the AirPlace module). Face and hit point
// still pick slab halves, log axes and facing exactly as against a real neighbour. Blocks that must
// hang off a face or stand on one (torches, ladders, buttons, carpets, rails, sand, gravel, ...) are
// refused: they would pop off or fall.
func PlanAirPlacement(target PlacedBlock, allowed func(PlacementPlan) bool) (PlacementPlan, bool) {
	if requiredSupportFace(strings.TrimPrefix(normalizeBlockName(target.Name), "minecraft:"), target.States) >= 0 ||
		IsNonSolidBlock(target.Name) { // also sand/gravel, doors, beds, flowers, rails: they need a block under them
		return PlacementPlan{}, false
	}
	inPlace := func(p PlacementPlan) PlacementPlan {
		p.Support, p.NeedSneak = target.Pos, false
		return p
	}
	air := func(Pos) (bool, string) { return true, "minecraft:air" }
	plan, ok := PlanPlacementWhere(target, air, false, func(p PlacementPlan) bool {
		return allowed == nil || allowed(inPlace(p))
	})
	if !ok {
		return PlacementPlan{}, false
	}
	return inPlace(plan), true
}

func requiredSupportFace(base string, states map[string]any) int32 {
	// Torches (modern or legacy).
	if td := stateString(states, "torch_facing_direction", ""); td != "" {
		switch td {
		case "top":
			return 1
		case "north":
			return 2
		case "south":
			return 3
		case "west":
			return 4
		case "east":
			return 5
		}
	}
	if base == "torch" || base == "soul_torch" {
		return 1
	}

	// Lanterns.
	if base == "lantern" || base == "soul_lantern" {
		if stateBool(states, "hanging") {
			return 0
		}
		return 1
	}

	// Wall-mounted blocks with facing_direction 2..5 or minecraft:facing_direction.
	if base == "ladder" || base == "wall_sign" || base == "wall_banner" ||
		strings.HasSuffix(base, "_wall_sign") || strings.HasSuffix(base, "_wall_banner") ||
		base == "tripwire_hook" || strings.HasSuffix(base, "_button") {
		if mfd := stateString(states, "minecraft:facing_direction", ""); mfd != "" {
			if f, ok := facingNameToFace(mfd); ok {
				return f
			}
		}
		if fd, ok := stateInt(states["facing_direction"]); ok {
			if (fd >= 2 && fd <= 5) || ((fd == 0 || fd == 1) && strings.HasSuffix(base, "_button")) {
				return fd
			}
		}
	}

	// Hopper points into the clicked support block face.
	if base == "hopper" {
		if fd, ok := stateInt(states["facing_direction"]); ok {
			switch fd {
			case 0:
				return 1
			case 2:
				return 3
			case 3:
				return 2
			case 4:
				return 5
			case 5:
				return 4
			}
		}
	}

	// Floor-required blocks.
	switch base {
	case "redstone_wire", "repeater", "unpowered_repeater", "powered_repeater",
		"comparator", "unpowered_comparator", "powered_comparator",
		"rail", "golden_rail", "powered_rail", "detector_rail", "activator_rail",
		"standing_sign", "standing_banner", "banner",
		"wooden_door", "iron_door", "bed", "flower_pot",
		"sand", "red_sand", "gravel", "anvil", "chipped_anvil", "damaged_anvil", "dragon_egg", "water",
		"snow_layer", "wheat", "carrots", "potatoes", "beetroot", "nether_wart", "sugar_cane", "reeds",
		"dandelion", "poppy", "blue_orchid", "allium", "azure_bluet", "red_tulip",
		"orange_tulip", "white_tulip", "pink_tulip", "oxeye_daisy", "cornflower",
		"lily_of_the_valley", "wither_rose", "sunflower", "lilac", "rose_bush", "peony":
		return 1
	}
	for _, suf := range []string{"_carpet", "_pressure_plate", "_sapling", "_door", "_bed", "_standing_sign", "_concrete_powder"} {
		if strings.HasSuffix(base, suf) {
			return 1
		}
	}
	return -1
}

// Companion returns the cell that the same placement occupies for a door or bed.
func Companion(block PlacedBlock) (Pos, bool) {
	name := strings.TrimPrefix(block.Name, "minecraft:")
	if strings.HasSuffix(name, "_door") && !stateBool(block.States, "upper_block_bit") {
		return Pos{X: block.Pos.X, Y: block.Pos.Y + 1, Z: block.Pos.Z}, true
	}
	if (name == "bed" || strings.HasSuffix(name, "_bed")) && !stateBool(block.States, "head_piece_bit") {
		dir := stateString(block.States, "minecraft:cardinal_direction", "")
		if d, ok := stateInt(block.States["direction"]); dir == "" && ok && d >= 0 && d <= 3 {
			dir = [...]string{"south", "west", "north", "east"}[d]
		}
		if dx, dz, ok := cardinalVec(dir); ok {
			return Pos{X: block.Pos.X + dx, Y: block.Pos.Y, Z: block.Pos.Z + dz}, true
		}
	}
	return Pos{}, false
}

// SupportCanBeRemoved identifies blocks whose placement only needs attachment to a surface
// for the initial click, without depending on it afterward.
func SupportCanBeRemoved(block PlacedBlock) bool {
	base := strings.TrimPrefix(block.Name, "minecraft:")
	return !block.NonSolid && !IsInteractiveBlock(block.Name) && requiredSupportFace(base, block.States) == -1 &&
		!strings.HasSuffix(base, "_lantern") && base != "lantern"
}

// desiredVerticalHalf returns +1 for top half, -1 for bottom half, 0 if unconstrained.
func desiredVerticalHalf(base string, states map[string]any) int {
	if vh := stateString(states, "minecraft:vertical_half", ""); vh != "" {
		if vh == "top" {
			return 1
		}
		if vh == "bottom" {
			return -1
		}
	}
	if _, has := states["top_slot_bit"]; has {
		if stateBool(states, "top_slot_bit") {
			return 1
		}
		return -1
	}
	if _, has := states["upside_down_bit"]; has {
		if stateBool(states, "upside_down_bit") {
			return 1
		}
		return -1
	}
	if strings.HasSuffix(base, "_slab") || strings.HasSuffix(base, "_stairs") || strings.HasSuffix(base, "_trapdoor") {
		return -1
	}
	return 0
}

func faceMatchesAxis(face int32, axis string) bool {
	switch axis {
	case "y":
		return face == 0 || face == 1
	case "z":
		return face == 2 || face == 3
	case "x":
		return face == 4 || face == 5
	default:
		return false
	}
}

// desiredAim returns the Bedrock player (yaw, pitch) for directional blocks.
func desiredAim(base string, states map[string]any) (ok bool, yaw, pitch float32) {
	if len(states) == 0 {
		return false, 0, 0
	}

	// Stairs: weirdo_direction (0=east, 1=west, 2=south, 3=north).
	// In Bedrock, stairs ascend away from the player's look direction, so player looks toward weirdo_direction.
	if wd, has := stateInt(states["weirdo_direction"]); has && wd >= 0 && wd <= 3 {
		switch wd {
		case 0:
			return true, -90, 0
		case 1:
			return true, 90, 0
		case 2:
			return true, 0, 0
		case 3:
			return true, 180, 0
		}
	}

	// 6-way blocks (piston, sticky_piston, observer, dispenser, dropper, barrel, crafter).
	if isSixWayBlock(base) {
		fd, has := stateInt(states["facing_direction"])
		if !has {
			if mfd := stateString(states, "minecraft:facing_direction", ""); mfd != "" {
				fd, has = facingNameToFace(mfd)
			}
		}
		if has && fd >= 0 && fd <= 5 {
			// In Bedrock, dispensers/pistons/droppers/barrels face toward the player (opposite of look direction).
			switch fd {
			case 0: // down -> player looks up (-90)
				return true, 0, -90
			case 1: // up -> player looks down (+90)
				return true, 0, 90
			case 2: // north (-Z) -> player looks south (0)
				return true, 0, 0
			case 3: // south (+Z) -> player looks north (180)
				return true, 180, 0
			case 4: // west (-X) -> player looks east (-90)
				return true, -90, 0
			case 5: // east (+X) -> player looks west (90)
				return true, 90, 0
			}
		}
	}

	// Cardinal blocks using minecraft:cardinal_direction.
	if cd := stateString(states, "minecraft:cardinal_direction", ""); cd != "" {
		if y, found := cardinalLookYaw(base, cd); found {
			return true, y, 0
		}
	}

	// Legacy facing_direction (2..5) on chests, furnaces, etc.
	if fd, has := stateInt(states["facing_direction"]); has && fd >= 2 && fd <= 5 {
		cd := ""
		switch fd {
		case 2:
			cd = "north"
		case 3:
			cd = "south"
		case 4:
			cd = "west"
		case 5:
			cd = "east"
		}
		if y, found := cardinalLookYaw(base, cd); found {
			return true, y, 0
		}
	}

	// Legacy direction (0=south, 1=west, 2=north, 3=east) on repeaters, comparators, doors, beds, gates, trapdoors.
	if dir, has := stateInt(states["direction"]); has && dir >= 0 && dir <= 3 {
		cd := ""
		switch dir {
		case 0:
			cd = "south"
		case 1:
			cd = "west"
		case 2:
			cd = "north"
		case 3:
			cd = "east"
		}
		if y, found := cardinalLookYaw(base, cd); found {
			return true, y, 0
		}
	}

	return false, 0, 0
}

func facingNameToFace(dir string) (int32, bool) {
	switch dir {
	case "down":
		return 0, true
	case "up":
		return 1, true
	case "north":
		return 2, true
	case "south":
		return 3, true
	case "west":
		return 4, true
	case "east":
		return 5, true
	default:
		return 0, false
	}
}

func isSixWayBlock(base string) bool {
	switch base {
	case "piston", "sticky_piston", "dispenser", "dropper", "observer", "barrel", "crafter":
		return true
	default:
		return false
	}
}

// cardinalLookYaw converts a target block's cardinal facing into the Bedrock player yaw needed
// when placing it (blocks like chests/furnaces/glazed terracotta face toward the player, while
// stairs/repeaters/comparators/doors/beds face away from the player).
func cardinalLookYaw(base, facing string) (float32, bool) {
	away := false
	switch {
	case strings.HasSuffix(base, "_stairs"),
		strings.Contains(base, "repeater"), strings.Contains(base, "comparator"),
		strings.HasSuffix(base, "_door"), base == "wooden_door", base == "iron_door",
		strings.HasSuffix(base, "_bed"), base == "bed",
		strings.HasSuffix(base, "_fence_gate"), base == "fence_gate":
		away = true
	}

	if away {
		switch facing {
		case "south":
			return 0, true
		case "west":
			return 90, true
		case "north":
			return 180, true
		case "east":
			return -90, true
		}
	} else {
		// Block front faces toward the player (look opposite to facing).
		switch facing {
		case "north":
			return 0, true
		case "east":
			return 90, true
		case "south":
			return 180, true
		case "west":
			return -90, true
		}
	}
	return 0, false
}
