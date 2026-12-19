package hack

import (
	"math"
	"strings"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
	"mcproxy/internal/miner"
)

// attackEntity sends a server-bound attack transaction and optional arm swing for target e.
func attackEntity(ctx Ctx, w *World, e *Entity, swing bool) error {
	slot, held, _ := prepareWeapon(ctx, w) // AutoWeapon, when on, swaps to the best weapon first
	err := ctx.SendToServer(&packet.InventoryTransaction{
		TransactionData: &protocol.UseItemOnEntityTransactionData{
			TargetEntityRuntimeID: e.RuntimeID,
			ActionType:            protocol.UseItemOnEntityActionAttack,
			HotBarSlot:            int32(slot),
			HeldItem:              held,
			Position:              w.Self.Pos,
		},
	})
	if err != nil {
		return err
	}
	if swing {
		return ctx.SendToServer(&packet.Animate{
			ActionType:      packet.AnimateActionSwingArm,
			EntityRuntimeID: w.Self.RuntimeID,
		})
	}
	return nil
}

// KillAura automatically attacks nearby living entities within range.
type KillAura struct {
	*Base
	rng   *FloatSetting
	cps   *IntSetting
	who   targetFilter
	multi *BoolSetting
	swing *BoolSetting
	los   *BoolSetting

	acc  int
	dead map[uint64]bool
}

func init() { Register(func() Module { return NewKillAura() }) }

// NewKillAura returns a disabled KillAura module.
func NewKillAura() *KillAura {
	b := NewBase("killaura", "KillAura", CatCombat, "Automatically attacks nearby living entities.")
	who := b.richTargetSettings(targetOpts{
		players: false, hostile: true, passive: false,
		rangeDef: 3.6, rangeMin: 1, rangeMax: 6, rangeStep: 0.1,
		ignoreFriends: true,
	})
	return &KillAura{
		Base:  b,
		rng:   who.rng,
		cps:   b.Int("cps", "CPS", 10, 1, 20),
		who:   who,
		multi: b.Bool("multi", "Multi", false),
		swing: b.Bool("swing", "Swing", true),
		los:   b.Bool("line_of_sight", "Line of sight", true),
	}
}

func (m *KillAura) OnDisable(Ctx, *World) error {
	m.acc = 0
	m.dead = nil
	return nil
}

func (m *KillAura) OnServerPacket(_ Ctx, _ *World, pk packet.Packet) (packet.Packet, bool) {
	switch p := pk.(type) {
	case *packet.UpdateAttributes:
		for _, a := range p.Attributes {
			if a.Name == "minecraft:health" {
				if a.Value <= 0 {
					if m.dead == nil {
						m.dead = map[uint64]bool{}
					}
					m.dead[p.EntityRuntimeID] = true
				} else {
					delete(m.dead, p.EntityRuntimeID)
				}
			}
		}
	case *packet.AddActor:
		delete(m.dead, p.EntityRuntimeID)
	case *packet.AddPlayer:
		delete(m.dead, p.EntityRuntimeID)
	case *packet.ChangeDimension:
		m.dead = nil
	}
	return pk, false
}

func (m *KillAura) OnTick(ctx Ctx, w *World) error {
	pruneDead(m.dead, w)
	if w.Self.Dead || w.Self.Tick == 0 {
		return nil
	}
	m.acc += m.cps.Value
	if m.acc < 20 {
		return nil
	}

	candidates := m.who.selectTargets(w, m.killauraKeep)
	if m.los != nil && m.los.Value && (w.BlockAt != nil || w.BlockStateAt != nil) && len(candidates) > 0 {
		eye := w.Self.Pos
		filtered := candidates[:0]
		for _, e := range candidates {
			if killauraHasLOS(w, eye, e) {
				filtered = append(filtered, e)
			}
		}
		candidates = filtered
	}
	if len(candidates) == 0 {
		m.acc = 20
		return nil
	}
	m.acc -= 20

	limit := 1
	if m.multi.Value {
		limit = min(3, len(candidates))
	}
	for _, target := range candidates[:limit] {
		if err := attackEntity(ctx, w, target, m.swing.Value); err != nil {
			return err
		}
	}
	return nil
}

func (m *KillAura) killauraKeep(e *Entity) bool {
	if !e.IsLiving() || e.Health < 0 || m.dead[e.RuntimeID] {
		return false
	}
	return m.who.match(e)
}

// killauraHasLOS checks whether any sample point on entity e's hitbox is reachable
// from the player's eye without passing through a full solid wall block.
func killauraHasLOS(w *World, eye mgl32.Vec3, e *Entity) bool {
	if w.DistanceToBox(e) <= 1.8 {
		return true
	}
	feet := e.Pos
	if e.IsPlayer {
		feet = feet.Sub(mgl32.Vec3{0, EyeHeight, 0})
	}
	h := killauraEntityHeight(e)
	midY := h * 0.5
	topY := h * 0.85
	if topY > h-0.1 {
		topY = h - 0.1
	}
	lowY := float32(0.35)
	if lowY > h*0.25 {
		lowY = h * 0.25
	}

	mid := feet.Add(mgl32.Vec3{0, midY, 0})
	if killauraRayClear(w, eye, mid) {
		return true
	}
	if killauraRayClear(w, eye, feet.Add(mgl32.Vec3{0, topY, 0})) {
		return true
	}
	if killauraRayClear(w, eye, feet.Add(mgl32.Vec3{0, lowY, 0})) {
		return true
	}

	// Check left/right shoulders at torso height so mobs peeking around a doorway or pillar corner still register.
	dx := float64(mid.X() - eye.X())
	dz := float64(mid.Z() - eye.Z())
	horiz := math.Hypot(dx, dz)
	if horiz > 0.01 {
		px := float32(-dz / horiz * 0.25)
		pz := float32(dx / horiz * 0.25)
		if killauraRayClear(w, eye, mid.Add(mgl32.Vec3{px, 0, pz})) {
			return true
		}
		if killauraRayClear(w, eye, mid.Add(mgl32.Vec3{-px, 0, -pz})) {
			return true
		}
	}
	return false
}

func killauraEntityHeight(e *Entity) float32 {
	if e.Height > 0 {
		h := e.Height
		if e.Scale > 0 {
			h *= e.Scale
		}
		if h < 0.3 {
			h = 0.3
		}
		return h
	}
	if e.IsPlayer {
		return 1.8
	}
	switch strings.TrimPrefix(e.Type, "minecraft:") {
	case "spider", "cave_spider", "silverfish", "endermite", "slime", "magma_cube",
		"chicken", "rabbit", "cat", "wolf", "pig", "bee", "vex", "bat", "frog", "axolotl", "fox", "turtle", "phantom":
		return 0.8
	case "enderman", "iron_golem", "warden", "ravager":
		return 2.7
	default:
		return 1.8
	}
}

// killauraRayClear reports whether no full solid wall block lies strictly between from and to.
// The starting cell (player's eye) and ending cell (target's body) are skipped so standing near
// a block edge, doorway, or ceiling never self-occludes.
func killauraRayClear(w *World, from, to mgl32.Vec3) bool {
	d := to.Sub(from)
	dist := d.Len()
	if dist <= 0.01 {
		return true
	}
	startCell := miner.Pos{
		X: int32(math.Floor(float64(from[0]))),
		Y: int32(math.Floor(float64(from[1]))),
		Z: int32(math.Floor(float64(from[2]))),
	}
	endCell := miner.Pos{
		X: int32(math.Floor(float64(to[0]))),
		Y: int32(math.Floor(float64(to[1]))),
		Z: int32(math.Floor(float64(to[2]))),
	}
	n := int(dist/0.25) + 1
	last := startCell
	for i := 1; i < n; i++ {
		p := from.Add(d.Mul(float32(i) / float32(n)))
		c := miner.Pos{
			X: int32(math.Floor(float64(p[0]))),
			Y: int32(math.Floor(float64(p[1]))),
			Z: int32(math.Floor(float64(p[2]))),
		}
		if c == last || c == startCell || c == endCell {
			continue
		}
		last = c
		name, ok := w.Block(c.X, c.Y, c.Z)
		if !ok {
			continue
		}
		if killauraBlocksLOS(name) {
			return false
		}
	}
	return true
}

// killauraBlocksLOS reports whether a block is a full solid wall that should block KillAura.
// Non-full, transparent, climbable, fluid, and decorative blocks do not block KillAura.
func killauraBlocksLOS(name string) bool {
	switch miner.Classify(name) {
	case miner.Air, miner.Passable, miner.Water, miner.Unknown:
		return false
	}
	short := strings.TrimPrefix(name, "minecraft:")
	if boreIsFluidOrFire(name) || boreIsNonFullBlockName(short) {
		return false
	}
	switch short {
	case "bed", "bamboo", "bamboo_sapling", "web", "cobweb", "ladder", "scaffolding",
		"cactus", "cake", "kelp", "seagrass", "azalea", "flowering_azalea",
		"farmland", "grass_path", "dirt_path", "daylight_detector", "daylight_detector_inverted",
		"enchanting_table", "lectern", "brewing_stand", "grindstone", "stonecutter",
		"composter", "pointed_dripstone", "end_portal_frame", "beacon", "conduit",
		"barrier", "light_block", "lily_pad", "waterlily", "tallgrass", "short_grass",
		"crimson_roots", "warped_roots", "hanging_roots", "nether_sprouts", "snow_layer":
		return false
	}
	if strings.HasSuffix(short, "_bed") {
		return false
	}
	for _, sub := range []string{
		"glass", "leaves", "slab", "stairs", "fence", "gate", "wall",
		"door", "pane", "bars", "carpet", "chest", "sign",
		"torch", "lantern", "rail", "chain", "rod", "vine",
		"candle", "pot", "anvil", "hopper", "cauldron", "bell", "skull", "head",
		"banner", "campfire", "portal", "dripleaf", "amethyst_bud", "amethyst_cluster",
		"coral_fan", "fungus", "fern", "flower", "sapling", "bush",
	} {
		if strings.Contains(short, sub) {
			return false
		}
	}
	return true
}
