package hack

import (
	"maps"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"

	"mcproxy/internal/social"
)

// EyeHeight is the distance from a player's feet to their eyes. Bedrock PlayerAuthInput.Position
// is the EYE position (feet + 1.62); World.Self.Pos stores that raw value.
const EyeHeight = 1.62

// MaxTrackedEntities caps World.Entities / byUnique so long single-dimension sessions stay bounded.
const MaxTrackedEntities = 2048

// Entity is one tracked actor (mob, player, item, projectile...).
type Entity struct {
	RuntimeID uint64
	UniqueID  int64
	Type      string // e.g. "minecraft:zombie"; "minecraft:player" for players
	Name      string // player username, custom nametag, or item name for dropped items
	ItemName  string // for IsItem() entities, the "minecraft:..." item name from AddItemActor
	ItemCount int    // for IsItem() entities, the stack size from AddItemActor
	Pos       mgl32.Vec3
	Yaw       float32
	Pitch     float32
	Health    float32 // 0 when unknown
	Width     float32 // protocol bounding box width when known (0 = use fallback table)
	Height    float32 // protocol bounding box height when known (0 = use fallback table)
	Scale     float32 // protocol visual/hitbox scale when known (0 = 1.0)
	IsPlayer  bool
	Owner     int64 // unique ID of who threw, cast or tamed it, 0 when unknown
}

// EffectState tracks an active status effect on the local player.
type EffectState struct {
	Amplifier  int32
	Duration   int32  // duration in ticks from the last MobEffect packet (<0 = infinite)
	ExpiryTick uint64 // Self.Tick at which the effect expires (0 = no expiry)
}

// Label is what to call e in messages: its name, else its type in plain words.
func (e *Entity) Label() string {
	if e.Name != "" {
		return e.Name
	}
	t := strings.TrimSuffix(strings.TrimPrefix(e.Type, "minecraft:"), "_v2")
	if t == "evocation_illager" {
		return "evoker"
	}
	return strings.ReplaceAll(t, "_", " ")
}

// IsHostile reports whether the entity is a hostile mob type.
func (e *Entity) IsHostile() bool { return hostileTypes[strings.TrimPrefix(e.Type, "minecraft:")] }

// IsItem reports whether the entity is a dropped item.
func (e *Entity) IsItem() bool { return e.Type == "minecraft:item" }

// IsLiving reports whether the entity is a mob or player (something you can attack).
func (e *Entity) IsLiving() bool {
	if e.IsPlayer {
		return true
	}
	t := strings.TrimPrefix(e.Type, "minecraft:")
	return t != "" && !nonLivingTypes[t]
}

var hostileTypes = setOf("zombie", "husk", "drowned", "skeleton", "stray", "bogged", "creeper", "spider",
	"cave_spider", "enderman", "witch", "slime", "magma_cube", "blaze", "ghast", "wither_skeleton",
	"piglin_brute", "hoglin", "zoglin", "phantom", "pillager",
	"vindicator", "evocation_illager", "ravager", "vex", "guardian", "elder_guardian", "shulker",
	"silverfish", "endermite", "warden", "breeze", "creaking", "zombie_villager", "zombie_villager_v2",
	"wither", "ender_dragon", "piglin")

var nonLivingTypes = setOf("item", "xp_orb", "arrow", "snowball", "egg", "ender_pearl", "thrown_trident",
	"fireball", "small_fireball", "dragon_fireball", "wither_skull", "wither_skull_dangerous",
	"splash_potion", "lingering_potion", "xp_bottle", "fishing_hook", "tnt", "falling_block",
	"minecart", "chest_minecart", "hopper_minecart", "tnt_minecart", "command_block_minecart", "boat",
	"chest_boat", "painting", "leash_knot", "armor_stand", "ender_crystal", "eye_of_ender_signal",
	"fireworks_rocket", "lightning_bolt", "area_effect_cloud", "shulker_bullet", "llama_spit",
	"evocation_fang", "wind_charge_projectile", "breeze_wind_charge_projectile", "ice_bomb",
	"agent", "tripod_camera", "npc", "balloon")

func setOf(xs ...string) map[string]bool {
	m := make(map[string]bool, len(xs))
	for _, x := range xs {
		m[x] = true
	}
	return m
}

type slotBorrow uint16

const (
	slotBorrowAutoEat slotBorrow = 1 << iota
	slotBorrowAutoPotion
	slotBorrowAutoTorch
	slotBorrowAutoFarm
	slotBorrowAutoWeapon
	slotBorrowMiner
	slotBorrowAutoTunnel
	slotBorrowAutoBuilder
	slotBorrowAutoPlacer
	slotBorrowSurface
	slotBorrowVoidRescue
	slotBorrowAutoShield
	slotBorrowElytra
)

type breakOwner uint8

const (
	breakOwnerTreeChop breakOwner = 1 << iota
	breakOwnerVeinMiner
	breakOwnerMiner
	breakOwnerAutoTunnel
	breakOwnerAutoBuilder
	breakOwnerSurface
	breakOwnerAutoMine
)

type toolJob uint8

const (
	toolJobTreeChop toolJob = 1 << iota
	toolJobVeinMiner
	toolJobMiner
	toolJobAutoTunnel
	toolJobSurface
	toolJobAutoMine
)

type moveOwner uint8

const (
	moveOwnerMiner moveOwner = 1 << iota
	moveOwnerAutoTunnel
	moveOwnerSurface
	moveOwnerPacketMove
	moveOwnerElytra
	moveOwnerAutoBuilder
)

// Self is the local player's state, updated from both directions.
type Self struct {
	RuntimeID uint64
	UniqueID  int64
	Name      string
	XUID      string
	Pos       mgl32.Vec3 // eye position, as in PlayerAuthInput
	Yaw       float32
	Pitch     float32
	Tick      uint64 // last PlayerAuthInput tick
	InputData protocol.InputFlags
	Health    float32
	Hunger    float32
	MoveSpeed float32 // minecraft:movement attribute (0.1 walking; changed by Speed/Slowness); 0 = unknown
	GameMode  int32
	WorldMode int32 // inherited when GameMode is GameTypeDefault
	Dimension int32
	HeldSlot  int    // hotbar slot 0-8
	InputMode uint32 // last non-zero PlayerAuthInput.InputMode (Mouse/Touch/GamePad)
	OnGround  bool   // updated from PlayerAuthInput / MovePlayer; defaults true in NewWorld
	Eating    bool   // true while AutoEat is temporarily holding food to eat
	Dead      bool   // set by a death (health 0), cleared on respawn
	// Corrections counts the server's movement corrections of the player since the session
	// began: each one snaps the client back, so a fast-rising count is the stutter players call lag.
	Corrections int
	Gliding     bool // the server's elytra glide flag for the local player (SetActorData); survives a rejoin mid-glide

	hasOnGround        bool
	slotBorrows        slotBorrow // modules currently borrowing the hotbar slot temporarily
	activeBreaks       breakOwner // modules currently mid-break (multi-tick blockBreaker active)
	toolJobs           toolJob    // modules currently running a tool-dependent job
	activeMoves        moveOwner  // modules currently owning player movement
	syntheticBreakTick uint64     // PlayerAuthInput tick carrying a module-injected StartBreak (e.g. AutoFarm)
	hasSyntheticBreak  bool
	equipEchoes        []equipEcho // slots we switched the client to, oldest first, until it echoes them
}

// equipEcho is one slot switch we told the client about (equipHotbarSlot).
type equipEcho struct {
	slot int
	at   time.Time
}

// equipEchoTTL is how long we wait for the client to echo a slot switch we made.
const equipEchoTTL = time.Second

// expectEquipEcho records that we selected slot on the client; it answers with its own MobEquipment.
func (s *Self) expectEquipEcho(slot int) {
	s.equipEchoes = append(s.equipEchoes, equipEcho{slot: slot, at: time.Now()})
	if len(s.equipEchoes) > 8 {
		s.equipEchoes = s.equipEchoes[1:]
	}
}

// takeEquipEcho reports whether a client slot pick is the echo of our oldest pending switch
// (echoes arrive in order), consuming it. Anything else is the player picking a slot.
func (s *Self) takeEquipEcho(slot int) bool {
	now := time.Now()
	for len(s.equipEchoes) > 0 && now.Sub(s.equipEchoes[0].at) > equipEchoTTL {
		s.equipEchoes = s.equipEchoes[1:]
	}
	if len(s.equipEchoes) == 0 || s.equipEchoes[0].slot != slot {
		return false
	}
	s.equipEchoes = s.equipEchoes[1:]
	return true
}

// isOwnEquipEcho reports whether pk is the client echoing a slot switch a module made. The server
// already has that switch, and a late echo would undo a newer one (and look like a manual pick to
// every module), so it is swallowed.
func (w *World) isOwnEquipEcho(pk packet.Packet) bool {
	eq, ok := pk.(*packet.MobEquipment)
	return ok && eq.EntityRuntimeID == w.Self.RuntimeID && eq.WindowID == protocol.WindowIDInventory &&
		w.Self.takeEquipEcho(int(eq.HotBarSlot))
}

func (s *Self) setSlotBorrow(owner slotBorrow, on bool) {
	if on {
		s.slotBorrows |= owner
	} else {
		s.slotBorrows &^= owner
	}
	if owner == slotBorrowAutoEat {
		s.Eating = on
	}
}

// SlotBorrowed reports whether any module is temporarily borrowing the hotbar slot.
func (s *Self) SlotBorrowed() bool {
	return s.Eating || s.slotBorrows != 0
}

// SlotBorrowedByOther reports whether any module other than self is borrowing the hotbar slot.
func (s *Self) SlotBorrowedByOther(self slotBorrow) bool {
	return (s.slotBorrows&^self) != 0 || (self != slotBorrowAutoEat && s.Eating)
}

func (s *Self) setBreaking(owner breakOwner, on bool) {
	if on {
		s.activeBreaks |= owner
	} else {
		s.activeBreaks &^= owner
	}
}

// Breaking reports whether any module currently has an active synthetic block break.
func (s *Self) Breaking() bool {
	return s.activeBreaks != 0
}

// BreakingByOther reports whether another module currently has an active synthetic block break.
func (s *Self) BreakingByOther(self breakOwner) bool {
	return (s.activeBreaks &^ self) != 0
}

func (s *Self) setToolJob(owner toolJob, on bool) {
	if on {
		s.toolJobs |= owner
	} else {
		s.toolJobs &^= owner
	}
}

// ToolJobActive reports whether a tool-dependent module (e.g. TreeChop or VeinMiner) has an active job.
func (s *Self) ToolJobActive() bool {
	return s.toolJobs != 0
}

// ToolJobByOther reports whether another tool-dependent module has an active job.
func (s *Self) ToolJobByOther(self toolJob) bool { return s.toolJobs&^self != 0 }

// MinerActive reports whether DiamondMiner is running: it eats and manages the hotbar itself.
func (s *Self) MinerActive() bool { return s.toolJobs&toolJobMiner != 0 }

// AutoTunnelActive reports whether AutoTunnel currently owns digging/movement.
func (s *Self) AutoTunnelActive() bool { return s.toolJobs&toolJobAutoTunnel != 0 }

func (s *Self) setMoveOwner(owner moveOwner, on bool) {
	if on {
		s.activeMoves |= owner
	} else {
		s.activeMoves &^= owner
	}
}

// Moving reports whether any module currently owns player movement.
func (s *Self) Moving() bool {
	return s.activeMoves != 0
}

// MovingByOther reports whether another module currently owns player movement.
func (s *Self) MovingByOther(self moveOwner) bool {
	return (s.activeMoves &^ self) != 0
}

// MoveConflictName returns the name of another module currently owning player movement, or "".
func (s *Self) MoveConflictName(self moveOwner) string {
	others := s.activeMoves &^ self
	switch {
	case others&moveOwnerMiner != 0:
		return "Diamond Miner"
	case others&moveOwnerAutoTunnel != 0:
		return "Tunnel"
	case others&moveOwnerSurface != 0:
		return "Surface"
	case others&moveOwnerPacketMove != 0:
		return "Move"
	case others&moveOwnerElytra != 0:
		return "Elytra"
	case others&moveOwnerAutoBuilder != 0:
		return "AutoBuild"
	default:
		return ""
	}
}

func (s *Self) markSyntheticBreak(tick uint64) {
	s.syntheticBreakTick = tick
	s.hasSyntheticBreak = true
}

func (s *Self) isSyntheticBreak(tick uint64) bool {
	return s.hasSyntheticBreak && s.syntheticBreakTick == tick
}

func (s *Self) clearModuleClaims() {
	s.Eating = false
	s.slotBorrows = 0
	s.activeBreaks = 0
	s.toolJobs = 0
	s.activeMoves = 0
	s.hasSyntheticBreak = false
	s.syntheticBreakTick = 0
	s.equipEchoes = nil
}

// Feet returns the feet position.
func (s *Self) Feet() mgl32.Vec3 { return s.Pos.Sub(mgl32.Vec3{0, EyeHeight, 0}) }

func abs32(v int32) int32 {
	if v < 0 {
		return -v
	}
	return v
}

// BlockHit is one block returned by World.ScanBlocksNear.
type BlockHit struct {
	X, Y, Z int32
	ID      uint32
}

// World is the tracked game state. The Manager updates it before calling module hooks, and
// only module hooks/ticks run while it is being read, so modules need no extra locking.
type World struct {
	Inv       InvScreen
	Self      Self
	actionbar actionbarState
	fog       fogState
	ghosts    ghostState
	DayTime   int32
	// PickedUp counts items this player picked up this session (from TakeItemActor), by item name.
	PickedUp map[string]int
	// Entities keyed by runtime ID.
	Entities map[uint64]*Entity
	// Effects tracks active status effects on the local player, keyed by packet.Effect* ID.
	Effects map[int32]EffectState
	// Inventory is the main inventory (window 0); slots 0-8 are the hotbar.
	Inventory []protocol.ItemInstance
	Offhand   protocol.ItemInstance
	Armour    []protocol.ItemInstance // helmet, chest, legs, boots
	// Client-initiated ItemStackRequest tracking (world_inventory.go).
	cursor            protocol.ItemInstance
	pendingStackReqs  map[int32][]stackSlotUndo
	pendingStackOrder []int32
	// ItemNames maps item network IDs to names like "minecraft:totem_of_undying".
	ItemNames map[int32]string
	ItemIDs   map[string]int32
	// Abilities is the last UpdateAbilities the server sent for the player, or nil.
	Abilities *packet.UpdateAbilities
	// BlockAt looks up the real (unfiltered) block name at (x, y, z) in the current dimension.
	BlockAt func(x, y, z int32) (name string, ok bool)
	// BlockStateAt optionally looks up the real block name and state properties (e.g. "growth",
	// "age") at (x, y, z). When nil, BlockState falls back to BlockAt with nil states.
	BlockStateAt func(x, y, z int32) (name string, states map[string]any, ok bool)
	// WaterloggedAt optionally reports whether the block at (x, y, z) stands in a water source of its own.
	WaterloggedAt func(x, y, z int32) bool
	// BlockIDAt returns the block's network runtime ID, sent with block clicks.
	BlockIDAt func(x, y, z int32) (uint32, bool)
	// BlockIDsSub returns an immutable layer-0 runtime ID snapshot for a loaded sub-chunk.
	BlockIDsSub func(dim, sx, sy, sz int32) (*[4096]uint32, bool)
	// ScanBlocksNear scans cached sub-chunks around (px, py, pz) for blocks matching match(id).
	ScanBlocksNear func(dim int32, px, py, pz, radius float32, match func(uint32) bool) []BlockHit
	// ChunkRevision optionally returns a monotonic cache revision so ESP modules can skip redundant scans.
	ChunkRevision func() uint64
	// Container is the currently open external container, or nil when none is open.
	Container *OpenContainer

	injected *packet.PlayerAuthInput // the last input that a module put a click in: it is no tap of the player

	byUnique map[int64]uint64
}

// NewWorld builds a World from the upstream game data.
func NewWorld(gd minecraft.GameData) *World {
	w := &World{
		Entities:  map[uint64]*Entity{},
		Effects:   map[int32]EffectState{},
		ItemNames: map[int32]string{},
		ItemIDs:   map[string]int32{},
		Inventory: make([]protocol.ItemInstance, 36),
		Armour:    make([]protocol.ItemInstance, 4),
		byUnique:  map[int64]uint64{},
	}
	w.Self.RuntimeID = gd.EntityRuntimeID
	w.Self.UniqueID = gd.EntityUniqueID
	w.Self.Pos = gd.PlayerPosition
	w.Self.Yaw, w.Self.Pitch = gd.Yaw, gd.Pitch
	w.Self.GameMode = gd.PlayerGameMode
	w.Self.WorldMode = gd.WorldGameMode
	w.DayTime = int32(gd.Time % 24000)
	w.Self.Dimension = gd.Dimension
	w.Self.Health = 20
	w.Self.Hunger = 20
	w.Self.OnGround = true
	w.Self.hasOnGround = true
	for _, it := range gd.Items {
		w.ItemNames[int32(it.RuntimeID)] = it.Name
		w.ItemIDs[it.Name] = int32(it.RuntimeID)
	}
	return w
}

// Block returns the "minecraft:..." block name at (x, y, z), or "", false when uncached or unwired.
func (w *World) Block(x, y, z int32) (string, bool) {
	if w == nil {
		return "", false
	}
	if w.BlockAt != nil {
		return w.BlockAt(x, y, z)
	}
	if w.BlockStateAt != nil {
		name, _, ok := w.BlockStateAt(x, y, z)
		return name, ok
	}
	return "", false
}

// BlockState returns the block name and state properties at (x, y, z).
func (w *World) BlockState(x, y, z int32) (string, map[string]any, bool) {
	if w == nil {
		return "", nil, false
	}
	if w.BlockStateAt != nil {
		return w.BlockStateAt(x, y, z)
	}
	if w.BlockAt != nil {
		name, ok := w.BlockAt(x, y, z)
		return name, nil, ok
	}
	return "", nil, false
}

// ItemName returns the name of the item ("" for air/unknown).
func (w *World) ItemName(it protocol.ItemInstance) string {
	if it.Stack.NetworkID == 0 || it.Stack.Count == 0 {
		return ""
	}
	return w.ItemNames[it.Stack.NetworkID]
}

// HeldItem returns the item in the selected hotbar slot.
func (w *World) HeldItem() protocol.ItemInstance {
	if w.Self.HeldSlot >= 0 && w.Self.HeldSlot < len(w.Inventory) {
		return w.Inventory[w.Self.HeldSlot]
	}
	return protocol.ItemInstance{}
}

// FindItem returns the first inventory slot whose item name contains substr, or -1.
func (w *World) FindItem(substr string) int {
	for i, it := range w.Inventory {
		if n := w.ItemName(it); n != "" && strings.Contains(n, substr) {
			return i
		}
	}
	return -1
}

// CountItem returns the total item count across Inventory slots whose item name contains nameSubstr.
func (w *World) CountItem(nameSubstr string) int {
	if w == nil || nameSubstr == "" {
		return 0
	}
	total := 0
	for _, it := range w.Inventory {
		if n := w.ItemName(it); n != "" && strings.Contains(n, nameSubstr) {
			total += int(it.Stack.Count)
		}
	}
	return total
}

// FreeSlots returns the number of empty slots in Inventory.
func (w *World) FreeSlots() int {
	if w == nil {
		return 0
	}
	free := 0
	for _, it := range w.Inventory {
		if it.Stack.NetworkID == 0 || it.Stack.Count == 0 {
			free++
		}
	}
	return free
}

// Effect returns the active status effect state for effectType, or (zero, false) if absent or expired.
func (w *World) Effect(effectType int32) (EffectState, bool) {
	if w == nil || len(w.Effects) == 0 {
		return EffectState{}, false
	}
	st, ok := w.Effects[effectType]
	if !ok {
		return EffectState{}, false
	}
	if st.ExpiryTick > 0 && w.Self.Tick >= st.ExpiryTick {
		return EffectState{}, false
	}
	return st, true
}

// ItemDropsNear returns dropped item entities (IsItem) within Euclidean distance r of p, closest first.
func (w *World) ItemDropsNear(p mgl32.Vec3, r float32) []*Entity {
	if w == nil || r < 0 {
		return nil
	}
	var out []*Entity
	for _, e := range w.Entities {
		if !e.IsItem() {
			continue
		}
		if e.Pos.Sub(p).Len() <= r {
			out = append(out, e)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		di, dj := out[i].Pos.Sub(p).Len(), out[j].Pos.Sub(p).Len()
		if di != dj {
			return di < dj
		}
		return out[i].RuntimeID < out[j].RuntimeID
	})
	return out
}

// EntityByUnique looks up an entity by its unique ID.
func (w *World) EntityByUnique(id int64) (*Entity, bool) {
	rt, ok := w.byUnique[id]
	if !ok {
		return nil, false
	}
	e, ok := w.Entities[rt]
	return e, ok
}

// Distance returns the distance from the player's eyes to the entity's position (feet). For
// reach checks use DistanceToBox.
func (w *World) Distance(e *Entity) float32 { return w.Self.Pos.Sub(e.Pos).Len() }

// DistanceToBox returns the distance from the player's eyes to the nearest point of the
// entity's hitbox.
func (w *World) DistanceToBox(e *Entity) float32 {
	lo, hi := e.box()
	eye := w.Self.Pos
	return eye.Sub(mgl32.Vec3{clamp32(eye.X(), lo.X(), hi.X()), clamp32(eye.Y(), lo.Y(), hi.Y()), clamp32(eye.Z(), lo.Z(), hi.Z())}).Len()
}

// box returns the corners of e's hitbox: the size the server sent, or a player's 0.6 by 1.8.
func (e *Entity) box() (lo, hi mgl32.Vec3) {
	feet, half, height := e.Pos, float32(0.3), float32(1.8)
	if e.IsPlayer { // a player's position is their eyes
		feet = feet.Sub(mgl32.Vec3{0, EyeHeight, 0})
	}
	if e.Width > 0 && e.Height > 0 {
		scale := e.Scale
		if scale <= 0 {
			scale = 1
		}
		half, height = e.Width*scale/2, e.Height*scale
	}
	return feet.Sub(mgl32.Vec3{half, 0, half}), feet.Add(mgl32.Vec3{half, height, half})
}

func clamp32(v, lo, hi float32) float32 {
	return float32(math.Max(float64(lo), math.Min(float64(hi), float64(v))))
}

// Nearby returns entities within radius (eye-to-hitbox) matching keep, closest first.
func (w *World) Nearby(radius float32, keep func(*Entity) bool) []*Entity {
	var out []*Entity
	for _, e := range w.Entities {
		if e.RuntimeID == w.Self.RuntimeID || (keep != nil && !keep(e)) {
			continue
		}
		if w.DistanceToBox(e) <= radius {
			out = append(out, e)
		}
	}
	sort.Slice(out, func(i, j int) bool { return w.DistanceToBox(out[i]) < w.DistanceToBox(out[j]) })
	return out
}

// LookAt returns the yaw/pitch (degrees, Minecraft convention) from the player's eyes to p.
func (w *World) LookAt(p mgl32.Vec3) (yaw, pitch float32) {
	d := p.Sub(w.Self.Pos)
	yaw = float32(math.Atan2(float64(-d.X()), float64(d.Z())) * 180 / math.Pi)
	horiz := math.Hypot(float64(d.X()), float64(d.Z()))
	pitch = float32(-math.Atan2(float64(d.Y()), horiz) * 180 / math.Pi)
	return yaw, pitch
}

// LookVector returns the unit direction for a yaw/pitch in degrees.
func LookVector(yaw, pitch float32) mgl32.Vec3 {
	y, p := float64(yaw)*math.Pi/180, float64(pitch)*math.Pi/180
	return mgl32.Vec3{float32(-math.Sin(y) * math.Cos(p)), float32(-math.Sin(p)), float32(math.Cos(y) * math.Cos(p))}
}

func (w *World) upsert(e *Entity) {
	if old, ok := w.Entities[e.RuntimeID]; ok && old.UniqueID != e.UniqueID {
		delete(w.byUnique, old.UniqueID)
	}
	if rt, ok := w.byUnique[e.UniqueID]; ok && rt != e.RuntimeID {
		delete(w.Entities, rt) // same entity respawned with a new runtime ID: drop the ghost
	}
	if _, exists := w.Entities[e.RuntimeID]; !exists {
		for len(w.Entities) >= MaxTrackedEntities {
			if !w.evictFarthestEntity() {
				break
			}
		}
	}
	w.Entities[e.RuntimeID] = e
	w.byUnique[e.UniqueID] = e.RuntimeID
}

// evictFarthestEntity removes the farthest tracked non-player entity (falling back to the
// farthest entity only if no non-player candidate exists), keeping Entities and byUnique in sync.
func (w *World) evictFarthestEntity() bool {
	var victim, anyVictim *Entity
	var victimDist, anyDist float32 = -1, -1
	selfPos := w.Self.Pos
	for _, cur := range w.Entities {
		if cur.RuntimeID == w.Self.RuntimeID {
			continue
		}
		d := selfPos.Sub(cur.Pos).LenSqr()
		if !cur.IsPlayer && (victim == nil || d > victimDist) {
			victim, victimDist = cur, d
		}
		if anyVictim == nil || d > anyDist {
			anyVictim, anyDist = cur, d
		}
	}
	if victim == nil {
		victim = anyVictim
	}
	if victim == nil {
		return false
	}
	delete(w.Entities, victim.RuntimeID)
	if rt, ok := w.byUnique[victim.UniqueID]; ok && rt == victim.RuntimeID {
		delete(w.byUnique, victim.UniqueID)
	}
	return true
}

func metaName(m protocol.EntityMetadata) string {
	if v, ok := m[protocol.EntityDataKeyName]; ok {
		if s, ok := v.(string); ok {
			return s
		}
	}
	return ""
}

func applyEntityMeta(e *Entity, m protocol.EntityMetadata) {
	if !e.IsPlayer {
		if n := metaName(m); n != "" {
			e.Name = n
		}
	}
	if v, ok := m[protocol.EntityDataKeyWidth].(float32); ok && v > 0 {
		e.Width = v
	}
	if v, ok := m[protocol.EntityDataKeyHeight].(float32); ok && v > 0 {
		e.Height = v
	}
	if v, ok := m[protocol.EntityDataKeyScale].(float32); ok && v > 0 {
		e.Scale = v
	}
	if v, ok := m[protocol.EntityDataKeyOwner].(int64); ok && v != 0 && v != -1 {
		e.Owner = v
	}
}

// ObserveClient updates state from a client->server packet.
func (w *World) ObserveClient(pk packet.Packet) {
	w.observeContainerClient(pk)
	switch p := pk.(type) {
	case *packet.PlayerAuthInput:
		w.Self.Pos = p.Position
		w.Self.Yaw, w.Self.Pitch = p.Yaw, p.Pitch
		w.Self.Tick = p.Tick
		w.Self.InputData = p.InputData
		if p.InputMode != packet.InputModeUndefined {
			w.Self.InputMode = p.InputMode
		}
		if p.InputData.Present() && p.InputData.Len() > packet.InputFlagVerticalCollision {
			switch {
			case p.InputData.Load(packet.InputFlagJumping) || p.InputData.Load(packet.InputFlagStartJumping):
				w.Self.OnGround = false
				w.Self.hasOnGround = true
			case p.InputData.Load(packet.InputFlagVerticalCollision):
				w.Self.OnGround = p.Delta.Y() <= 0.05
				w.Self.hasOnGround = true
			case p.Delta.Y() != 0:
				w.Self.OnGround = false
				w.Self.hasOnGround = true
			}
		}
		for id, st := range w.Effects {
			if st.ExpiryTick > 0 && p.Tick >= st.ExpiryTick {
				delete(w.Effects, id)
			}
		}
	case *packet.MobEquipment:
		if p.EntityRuntimeID == w.Self.RuntimeID && p.WindowID == protocol.WindowIDInventory {
			w.Self.HeldSlot = int(p.HotBarSlot)
		}
	case *packet.ItemStackRequest:
		w.observeStackRequestClient(p)
	case *packet.Text:
		if p.TextType == packet.TextTypeChat {
			if p.SourceName != "" && w.Self.Name == "" {
				w.Self.Name = social.StripFormatting(p.SourceName)
			}
			if p.XUID != "" && w.Self.XUID == "" {
				w.Self.XUID = p.XUID
			}
		}
	}
}

// ObserveServer updates state from a server->client packet.
func (w *World) ObserveServer(pk packet.Packet) {
	w.observeContainerServer(pk)
	switch p := pk.(type) {
	case *packet.CorrectPlayerMovePrediction:
		if p.PredictionType == packet.PredictionTypePlayer {
			w.Self.Corrections++
		}
	case *packet.AddActor:
		e := &Entity{RuntimeID: p.EntityRuntimeID, UniqueID: p.EntityUniqueID, Type: p.EntityType,
			Name: metaName(p.EntityMetadata), Pos: p.Position, Yaw: p.Yaw, Pitch: p.Pitch}
		applyEntityMeta(e, p.EntityMetadata)
		w.upsert(e)
	case *packet.AddPlayer:
		e := &Entity{RuntimeID: p.EntityRuntimeID, UniqueID: p.AbilityData.EntityUniqueID,
			Type: "minecraft:player", Name: p.Username, Pos: p.Position, Yaw: p.Yaw, Pitch: p.Pitch, IsPlayer: true}
		applyEntityMeta(e, p.EntityMetadata)
		w.upsert(e)
	case *packet.PlayerList:
		for _, e := range p.Entries {
			if e.ActionType == protocol.PlayerListActionAdd && w.Self.UniqueID != 0 && e.EntityUniqueID == w.Self.UniqueID {
				if e.Username != "" && w.Self.Name == "" {
					w.Self.Name = e.Username
				}
				if e.XUID != "" && w.Self.XUID == "" {
					w.Self.XUID = e.XUID
				}
			}
		}
	case *packet.AddItemActor:
		itemName := w.ItemName(p.Item)
		w.upsert(&Entity{RuntimeID: p.EntityRuntimeID, UniqueID: p.EntityUniqueID, Type: "minecraft:item",
			Name: itemName, ItemName: itemName, ItemCount: int(p.Item.Stack.Count), Pos: p.Position})
	case *packet.TakeItemActor:
		// Live 2026-11-26 (BDS 1.26.66): pickups send no InventorySlot during the session, so count
		// what we pick up from the take animation instead.
		if p.TakerEntityRuntimeID == w.Self.RuntimeID {
			if e, ok := w.Entities[p.ItemEntityRuntimeID]; ok && e.IsItem() && e.ItemName != "" {
				if w.PickedUp == nil {
					w.PickedUp = map[string]int{}
				}
				n := e.ItemCount
				if n <= 0 {
					n = 1
				}
				w.PickedUp[e.ItemName] += n
			}
		}
	case *packet.RemoveActor:
		if rt, ok := w.byUnique[p.EntityUniqueID]; ok {
			delete(w.Entities, rt)
			delete(w.byUnique, p.EntityUniqueID)
		}
	case *packet.MoveActorAbsolute:
		if e, ok := w.Entities[p.EntityRuntimeID]; ok {
			e.Pos = p.Position
			e.Pitch, e.Yaw = p.Rotation.X(), p.Rotation.Y()
		}
	case *packet.MoveActorDelta:
		if e, ok := w.Entities[p.EntityRuntimeID]; ok {
			if v, ok := p.PositionX.Value(); ok {
				e.Pos[0] = v
			}
			if v, ok := p.PositionY.Value(); ok {
				e.Pos[1] = v
			}
			if v, ok := p.PositionZ.Value(); ok {
				e.Pos[2] = v
			}
			if v, ok := p.RotationY.Value(); ok {
				e.Yaw = v
			}
			if v, ok := p.RotationX.Value(); ok {
				e.Pitch = v
			}
		}
	case *packet.MovePlayer:
		if p.EntityRuntimeID == w.Self.RuntimeID {
			w.Self.Pos = p.Position
			w.Self.Yaw, w.Self.Pitch = p.Yaw, p.Pitch
			w.Self.OnGround = p.OnGround
			w.Self.hasOnGround = true
		} else if e, ok := w.Entities[p.EntityRuntimeID]; ok {
			e.Pos = p.Position
			e.Yaw, e.Pitch = p.Yaw, p.Pitch
		}
	case *packet.MobEffect:
		if p.EntityRuntimeID == w.Self.RuntimeID {
			if w.Effects == nil {
				w.Effects = map[int32]EffectState{}
			}
			switch p.Operation {
			case packet.MobEffectAdd, packet.MobEffectModify:
				if p.Duration == 0 {
					delete(w.Effects, p.EffectType)
				} else {
					var expiry uint64
					if p.Duration > 0 {
						base := w.Self.Tick
						if p.Tick > 0 && p.Tick+uint64(p.Duration) > w.Self.Tick {
							base = p.Tick
						}
						expiry = base + uint64(p.Duration)
					}
					w.Effects[p.EffectType] = EffectState{
						Amplifier:  p.Amplifier,
						Duration:   p.Duration,
						ExpiryTick: expiry,
					}
				}
			case packet.MobEffectRemove:
				delete(w.Effects, p.EffectType)
			}
		}
	case *packet.SetActorData:
		if e, ok := w.Entities[p.EntityRuntimeID]; ok {
			applyEntityMeta(e, p.EntityMetadata)
		}
		if p.EntityRuntimeID == w.Self.RuntimeID {
			if _, ok := p.EntityMetadata[protocol.EntityDataKeyFlags]; ok {
				w.Self.Gliding = p.EntityMetadata.Flag(protocol.EntityDataKeyFlags, protocol.EntityDataFlagGliding)
			}
		}
	case *packet.UpdateAttributes:
		for _, a := range p.Attributes {
			switch a.Name {
			case "minecraft:health":
				if p.EntityRuntimeID == w.Self.RuntimeID {
					w.Self.Health = a.Value
					if a.Value <= 0 {
						w.Self.Dead = true
					}
				} else if e, ok := w.Entities[p.EntityRuntimeID]; ok {
					e.Health = a.Value
				}
			case "minecraft:player.hunger":
				if p.EntityRuntimeID == w.Self.RuntimeID {
					w.Self.Hunger = a.Value
				}
			case "minecraft:movement":
				if p.EntityRuntimeID == w.Self.RuntimeID {
					w.Self.MoveSpeed = a.Value
				}
			}
		}
	case *packet.SetTime:
		w.DayTime = p.Time % 24000
	case *packet.SetHealth:
		w.Self.Health = float32(p.Health)
		if p.Health <= 0 {
			w.Self.Dead = true
		}
	case *packet.Respawn:
		w.Self.Pos = p.Position
		if p.State == packet.RespawnStateReadyToSpawn {
			w.Self.Dead = false
			w.Self.Health = 20
			w.Self.clearModuleClaims()
			w.clearPendingStackReqs()
			clear(w.Effects)
		}
	case *packet.ChangeDimension:
		w.Self.Dimension = p.Dimension
		w.Self.Pos = p.Position
		w.Self.clearModuleClaims()
		w.clearPendingStackReqs()
		w.Entities = map[uint64]*Entity{}
		w.byUnique = map[int64]uint64{}
	case *packet.UpdateAbilities:
		if p.AbilityData.EntityUniqueID == w.Self.UniqueID {
			w.Abilities = flyCloneAbilities(p)
		}
	case *packet.SetPlayerGameType:
		w.Self.GameMode = p.GameType
	case *packet.SetDefaultGameType:
		w.Self.WorldMode = p.GameType
	case *packet.InventoryContent:
		switch p.WindowID {
		case protocol.WindowIDInventory:
			w.Inventory = append(w.Inventory[:0], p.Content...)
			for len(w.Inventory) < 36 {
				w.Inventory = append(w.Inventory, protocol.ItemInstance{})
			}
			w.clearPendingStackReqs()
		case protocol.WindowIDOffHand:
			if len(p.Content) > 0 {
				w.Offhand = p.Content[0]
			}
		case protocol.WindowIDArmour:
			w.Armour = append(w.Armour[:0], p.Content...)
		}
	case *packet.PlayerArmourDamage:
		// The wear of worn pieces comes as a total here, not as InventorySlot (live 2026-12-23).
		for _, e := range p.List {
			if e.ArmourSlot >= 0 && int(e.ArmourSlot) < len(w.Armour) && w.Armour[e.ArmourSlot].Stack.Count > 0 {
				it := &w.Armour[e.ArmourSlot].Stack
				nbt := maps.Clone(it.NBTData) // the packet that brought the item still holds this map
				if nbt == nil {
					nbt = map[string]any{}
				}
				nbt["Damage"] = int32(e.Damage)
				it.NBTData = nbt
			}
		}
	case *packet.InventoryTransaction:
		// BDS 1.26 reports pickups (and other server-side slot changes) as legacy transaction actions on
		// the player's inventory, not as InventorySlot (live 2026-11-26).
		for _, a := range p.Actions {
			win, ok := a.WindowID.Value()
			if a.SourceType != protocol.InventoryActionSourceContainer || !ok {
				continue
			}
			switch int32(win) {
			case protocol.WindowIDInventory:
				if a.InventorySlot < 36 {
					for int(a.InventorySlot) >= len(w.Inventory) {
						w.Inventory = append(w.Inventory, protocol.ItemInstance{})
					}
					w.Inventory[a.InventorySlot] = a.NewItem
				}
			case protocol.WindowIDOffHand:
				w.Offhand = a.NewItem
			}
		}
	case *packet.InventorySlot:
		switch p.WindowID {
		case protocol.WindowIDInventory:
			if p.Slot >= 64 { // a bad slot number must not grow the slice without bound
				break
			}
			for int(p.Slot) >= len(w.Inventory) {
				w.Inventory = append(w.Inventory, protocol.ItemInstance{})
			}
			w.Inventory[p.Slot] = p.NewItem
		case protocol.WindowIDOffHand:
			w.Offhand = p.NewItem
		case protocol.WindowIDArmour:
			if p.Slot >= 4 {
				break
			}
			for int(p.Slot) >= len(w.Armour) {
				w.Armour = append(w.Armour, protocol.ItemInstance{})
			}
			w.Armour[p.Slot] = p.NewItem
		}
	case *packet.MobEquipment:
		if p.EntityRuntimeID == w.Self.RuntimeID && p.WindowID == protocol.WindowIDInventory {
			w.Self.HeldSlot = int(p.HotBarSlot)
		}
	case *packet.ItemStackResponse:
		w.observeStackResponseServer(p)
	}
}
