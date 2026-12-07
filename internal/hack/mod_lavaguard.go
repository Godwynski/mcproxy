package hack

import (
	"fmt"
	"image/color"
	"math"
	"slices"

	"mcproxy/internal/xray"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

const (
	lavaguardBoxNS         uint64 = uint64(0x4C47) << 48
	lavaguardFaceBaseNS    uint64 = 0x4C48 // 0x4C48..0x4C4D for faces 0..5
	lavaguardAlertDuration uint64 = 80     // 4s at 20 Hz
	lavaguardWarnCooldown  uint64 = 10     // 0.5s between break alerts
	lavaguardProxCooldown  uint64 = 40     // 2s between proximity alerts
	lavaguardProxCadence   uint64 = 4      // check gaze/ceiling every 200ms

	lavaguardFogLava   = "mcproxy:clear_lava"
	lavaguardFogNether = "mcproxy:clear_nether"
)

var lavaguardDangerColor = color.RGBA{R: 255, G: 30, B: 30, A: 255}

type lavaguardSpot struct {
	x, y, z int32
}

type lavaguardHighlight struct {
	dim    int32
	expire uint64
}

// LavaGuard prevents surprise lava deaths while mining (especially in the Nether) by
// clearing lava/Nether fog via the proxy resource pack, warning and optionally blocking
// block breaks touching lava, and highlighting hidden lava ahead or above the player.
type LavaGuard struct {
	*Base
	clearLavaFog   *BoolSetting
	clearNetherFog *BoolSetting
	mineGuard      *BoolSetting
	blockBreak     *BoolSetting
	proximity      *IntSetting

	tick          uint64
	lastWarnTick  uint64
	hasWarned     bool
	lastProxTick  uint64
	hasProxWarned bool

	upstreamFog  []string
	pushedFog    []string
	hasPushedFog bool

	highlights map[lavaguardSpot]lavaguardHighlight
	activeIDs  map[uint64]struct{}
}

func init() { Register(func() Module { return NewLavaGuard() }) }

// NewLavaGuard returns a disabled LavaGuard module.
func NewLavaGuard() *LavaGuard {
	b := NewBase("lavaguard", "LavaGuard", CatRender, "Clears lava/Nether fog and warns or blocks mining into hidden lava (Sneak to override).")
	return &LavaGuard{
		Base:           b,
		clearLavaFog:   b.Bool("clear_lava_fog", "Clear Lava Fog", true),
		clearNetherFog: b.Bool("clear_nether_fog", "Clear Nether Fog", true),
		mineGuard:      b.Bool("mine_guard", "Mine Guard", true),
		blockBreak:     b.Bool("block_break", "Block Break Into Lava", true),
		proximity:      b.Int("proximity", "Lava Proximity Alert", 4, 0, 12),
		highlights:     map[lavaguardSpot]lavaguardHighlight{},
		activeIDs:      map[uint64]struct{}{},
	}
}

func (m *LavaGuard) OnEnable(ctx Ctx, w *World) error {
	m.tick = 0
	m.hasWarned = false
	m.hasProxWarned = false
	m.hasPushedFog = false
	return m.syncFog(ctx, w.Self.Dimension)
}

func (m *LavaGuard) OnDisable(ctx Ctx, _ *World) error {
	m.tick = 0
	m.hasWarned = false
	m.hasProxWarned = false
	var firstErr error
	if m.hasPushedFog {
		restore := append([]string(nil), m.upstreamFog...)
		if err := ctx.SendToClient(&packet.PlayerFog{Stack: restore}); err != nil {
			firstErr = err
		}
		m.hasPushedFog = false
		m.pushedFog = nil
	}
	if len(m.activeIDs) > 0 {
		removals := make([]protocol.PrimitiveShape, 0, len(m.activeIDs))
		for id := range m.activeIDs {
			removals = append(removals, blockespRemoveShape(id))
		}
		clear(m.activeIDs)
		clear(m.highlights)
		if err := blockespSendBatched(ctx, removals); err != nil && firstErr == nil {
			firstErr = err
		}
	} else {
		clear(m.highlights)
	}
	return firstErr
}

func (m *LavaGuard) OnServerPacket(_ Ctx, w *World, pk packet.Packet) (packet.Packet, bool) {
	switch p := pk.(type) {
	case *packet.ChangeDimension:
		clear(m.activeIDs)
		clear(m.highlights)
		m.hasPushedFog = false
		m.pushedFog = nil
	case *packet.PlayerFog:
		m.upstreamFog = append([]string(nil), p.Stack...)
		desired := m.desiredFogStack(w.Self.Dimension)
		if len(desired) > 0 {
			m.pushedFog = append([]string(nil), desired...)
			m.hasPushedFog = true
			return &packet.PlayerFog{Stack: desired}, false
		}
	}
	return pk, false
}

func (m *LavaGuard) OnClientPacket(ctx Ctx, w *World, pk packet.Packet) (packet.Packet, bool) {
	if !m.mineGuard.Value {
		return pk, false
	}

	switch p := pk.(type) {
	case *packet.PlayerAuthInput:
		actions, ok := p.BlockActions.Value()
		if !ok || len(actions) == 0 {
			return pk, false
		}
		sneaking := isSneakingFlags(p.InputData)
		var kept []protocol.PlayerBlockAction
		blockedAny := false
		var dangerSpots []lavaguardSpot
		var dangerDir string

		for _, act := range actions {
			if !isBreakBlockAction(act.Action) {
				kept = append(kept, act)
				continue
			}
			spots, dir := findAdjacentLava(w, act.BlockPos.X(), act.BlockPos.Y(), act.BlockPos.Z())
			if len(spots) == 0 {
				kept = append(kept, act)
				continue
			}
			dangerSpots = append(dangerSpots, spots...)
			if dangerDir == "" || dir == "ABOVE" {
				dangerDir = dir
			}
			if m.blockBreak.Value && !sneaking {
				blockedAny = true
				continue
			}
			kept = append(kept, act)
		}

		if len(dangerSpots) > 0 {
			m.markLavaDanger(ctx, w, dangerSpots, dangerDir, blockedAny)
		}
		if !blockedAny {
			return pk, false
		}
		cp := *p
		if len(kept) == 0 {
			cp.BlockActions = protocol.Optional[[]protocol.PlayerBlockAction]{}
			cp.InputData.Unset(packet.InputFlagPerformBlockActions)
		} else {
			cp.BlockActions = protocol.Option(kept)
		}
		return &cp, false

	case *packet.PlayerAction:
		if !isBreakBlockAction(p.ActionType) {
			return pk, false
		}
		spots, dir := findAdjacentLava(w, p.BlockPosition.X(), p.BlockPosition.Y(), p.BlockPosition.Z())
		if len(spots) == 0 {
			return pk, false
		}
		blocked := m.blockBreak.Value && !isSneakingFlags(w.Self.InputData)
		m.markLavaDanger(ctx, w, spots, dir, blocked)
		if blocked {
			return pk, true
		}
	}
	return pk, false
}

func (m *LavaGuard) OnTick(ctx Ctx, w *World) error {
	m.tick++

	if err := m.syncFog(ctx, w.Self.Dimension); err != nil {
		return err
	}

	if m.proximity.Value > 0 && m.tick%lavaguardProxCadence == 0 {
		m.checkProximity(ctx, w)
	}

	return m.syncHighlights(ctx, w)
}

func (m *LavaGuard) desiredFogStack(dim int32) []string {
	var extra string
	if dim == packet.DimensionNether && m.clearNetherFog.Value {
		extra = lavaguardFogNether
	} else if m.clearLavaFog.Value {
		extra = lavaguardFogLava
	}
	if extra == "" {
		return nil
	}
	stack := make([]string, 0, len(m.upstreamFog)+1)
	for _, entry := range m.upstreamFog {
		if entry != lavaguardFogLava && entry != lavaguardFogNether {
			stack = append(stack, entry)
		}
	}
	stack = append(stack, extra)
	return stack
}

func (m *LavaGuard) syncFog(ctx Ctx, dim int32) error {
	desired := m.desiredFogStack(dim)
	if len(desired) == 0 {
		if m.hasPushedFog {
			restore := append([]string(nil), m.upstreamFog...)
			m.hasPushedFog = false
			m.pushedFog = nil
			return ctx.SendToClient(&packet.PlayerFog{Stack: restore})
		}
		return nil
	}
	if m.hasPushedFog && slices.Equal(m.pushedFog, desired) {
		return nil
	}
	m.pushedFog = append([]string(nil), desired...)
	m.hasPushedFog = true
	return ctx.SendToClient(&packet.PlayerFog{Stack: desired})
}

func (m *LavaGuard) markLavaDanger(ctx Ctx, w *World, spots []lavaguardSpot, dir string, blocked bool) {
	dim := w.Self.Dimension
	exp := m.tick + lavaguardAlertDuration
	for _, sp := range spots {
		m.highlights[sp] = lavaguardHighlight{dim: dim, expire: exp}
	}
	_ = m.syncHighlights(ctx, w)

	if m.hasWarned && m.tick-m.lastWarnTick < lavaguardWarnCooldown {
		return
	}
	m.lastWarnTick = m.tick
	m.hasWarned = true

	msg := fmt.Sprintf("§c⚠ LAVA %s!", dir)
	if blocked {
		msg = fmt.Sprintf("§c⚠ BLOCKED — LAVA %s! §7(Sneak to override)", dir)
	}
	_ = ctx.SendToClient(&packet.SetTitle{
		ActionType:      packet.TitleActionSetActionBar,
		Text:            msg,
		FadeInDuration:  0,
		RemainDuration:  30,
		FadeOutDuration: 10,
	})
	_ = ctx.SendToClient(&packet.PlaySound{
		SoundName:                "note.bass",
		Position:                 w.Self.Pos,
		Volume:                   1.0,
		Pitch:                    0.55,
		BypassListenerRangeCheck: true,
	})
}

func (m *LavaGuard) checkProximity(ctx Ctx, w *World) {
	if w.BlockAt == nil && w.BlockStateAt == nil && w.BlockIDAt == nil {
		return
	}
	maxDist := m.proximity.Value
	eye := w.Self.Pos
	px := int32(math.Floor(float64(eye.X())))
	py := int32(math.Floor(float64(eye.Y())))
	pz := int32(math.Floor(float64(eye.Z())))

	var found []lavaguardSpot
	foundDir := ""
	foundDist := 0

	// 1) Check directly above the player's head first (ceiling lava is the #1 hazard).
	for dy := int32(1); dy <= int32(maxDist); dy++ {
		if isLavaAt(w, px, py+dy, pz) {
			found = append(found, lavaguardSpot{px, py + dy, pz})
			foundDir = "ABOVE"
			foundDist = int(dy)
			break
		}
	}

	// 2) Cast a ray along the player's look vector out to maxDist blocks.
	if len(found) == 0 {
		yawRad := float64(w.Self.Yaw) * math.Pi / 180.0
		pitchRad := float64(w.Self.Pitch) * math.Pi / 180.0
		dx := -math.Sin(yawRad) * math.Cos(pitchRad)
		dy := -math.Sin(pitchRad)
		dz := math.Cos(yawRad) * math.Cos(pitchRad)

		seen := map[lavaguardSpot]bool{}
		for step := 1; step <= maxDist*2; step++ {
			t := float64(step) * 0.5
			bx := int32(math.Floor(float64(eye.X()) + dx*t))
			by := int32(math.Floor(float64(eye.Y()) + dy*t))
			bz := int32(math.Floor(float64(eye.Z()) + dz*t))
			sp := lavaguardSpot{bx, by, bz}
			if seen[sp] {
				continue
			}
			seen[sp] = true
			if isLavaAt(w, bx, by, bz) {
				found = append(found, sp)
				foundDir = "AHEAD"
				foundDist = max(1, int(math.Round(t)))
				break
			}
		}
	}

	if len(found) == 0 {
		return
	}
	dim := w.Self.Dimension
	exp := m.tick + lavaguardAlertDuration
	for _, sp := range found {
		m.highlights[sp] = lavaguardHighlight{dim: dim, expire: exp}
	}

	if m.hasProxWarned && m.tick-m.lastProxTick < lavaguardProxCooldown {
		return
	}
	m.lastProxTick = m.tick
	m.hasProxWarned = true

	_ = ctx.SendToClient(&packet.SetTitle{
		ActionType:      packet.TitleActionSetActionBar,
		Text:            fmt.Sprintf("§6⚠ LAVA %dm %s!", foundDist, foundDir),
		FadeInDuration:  0,
		RemainDuration:  30,
		FadeOutDuration: 10,
	})
}

func (m *LavaGuard) syncHighlights(ctx Ctx, w *World) error {
	dim := w.Self.Dimension
	eye := w.Self.Pos
	desired := map[uint64]protocol.PrimitiveShape{}

	for sp := range m.highlights {
		if m.highlights[sp].dim != dim || m.tick >= m.highlights[sp].expire || !isLavaAt(w, sp.x, sp.y, sp.z) {
			delete(m.highlights, sp)
		}
	}

	for sp := range m.highlights {
		center := mgl32.Vec3{float32(sp.x) + 0.5, float32(sp.y) + 0.5, float32(sp.z) + 0.5}
		boxID := blockespPackID(lavaguardBoxNS, dim, sp.x, sp.y, sp.z)
		desired[boxID] = xray.MakeBlockBoxShape(boxID, dim, center, lavaguardDangerColor, 48)
		var hiddenMask uint8
		for idx, d := range xray.BlockFaceDirs {
			if _, same := m.highlights[lavaguardSpot{sp.x + d[0], sp.y + d[1], sp.z + d[2]}]; same {
				hiddenMask |= 1 << uint(idx)
			}
		}
		for _, f := range xray.VisibleBlockFaces(eye.X(), eye.Y(), eye.Z(), sp.x, sp.y, sp.z, hiddenMask, false) {
			fID := blockespPackID((lavaguardFaceBaseNS+uint64(f.Index))<<48, dim, sp.x, sp.y, sp.z)
			desired[fID] = xray.MakeBlockFaceShape(fID, dim, center.Add(f.Offset), f.Rotation, lavaguardDangerColor, 48)
		}
	}

	var delta []protocol.PrimitiveShape
	for id := range m.activeIDs {
		if _, keep := desired[id]; !keep {
			delta = append(delta, blockespRemoveShape(id))
			delete(m.activeIDs, id)
		}
	}
	for id, sh := range desired {
		if _, exists := m.activeIDs[id]; !exists {
			delta = append(delta, sh)
			m.activeIDs[id] = struct{}{}
		}
	}
	return blockespSendBatched(ctx, delta)
}

func isBreakBlockAction(act int32) bool {
	switch act {
	case protocol.PlayerActionStartBreak,
		protocol.PlayerActionCrackBreak,
		protocol.PlayerActionContinueDestroyBlock,
		protocol.PlayerActionPredictDestroyBlock,
		protocol.PlayerActionCreativePlayerDestroyBlock:
		return true
	default:
		return false
	}
}

func isSneakingFlags(flags protocol.InputFlags) bool {
	return flags.Load(packet.InputFlagSneaking) ||
		flags.Load(packet.InputFlagSneakDown) ||
		flags.Load(packet.InputFlagSneakCurrentRaw)
}

func isLavaAt(w *World, x, y, z int32) bool {
	if w.BlockIDAt != nil {
		if id, ok := w.BlockIDAt(x, y, z); ok {
			return xray.IsLavaID(id)
		}
	}
	if name, ok := w.Block(x, y, z); ok {
		return xray.IsLavaName(name)
	}
	return false
}

var neighborCheckOrder = []struct {
	dx, dy, dz int32
	label      string
}{
	{0, 1, 0, "ABOVE"},
	{0, -1, 0, "BELOW"},
	{0, 0, -1, "NORTH"},
	{0, 0, 1, "SOUTH"},
	{1, 0, 0, "EAST"},
	{-1, 0, 0, "WEST"},
}

func findAdjacentLava(w *World, bx, by, bz int32) ([]lavaguardSpot, string) {
	var spots []lavaguardSpot
	firstDir := ""
	for _, n := range neighborCheckOrder {
		nx, ny, nz := bx+n.dx, by+n.dy, bz+n.dz
		if isLavaAt(w, nx, ny, nz) {
			spots = append(spots, lavaguardSpot{nx, ny, nz})
			if firstDir == "" {
				firstDir = n.label
			}
		}
	}
	return spots, firstDir
}
