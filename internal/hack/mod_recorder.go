package hack

import (
	"bufio"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"runtime/debug"
	"strings"
	"sync"
	"time"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

const (
	recorderQueue    = 4096     // lines waiting for the writer before new ones are dropped
	recorderMaxBytes = 64 << 20 // per file; the rest of the session is dropped
	recorderRecent   = 8        // inputs kept to show what led up to each correction
)

// Recorder writes a compact JSON-lines journal of the session for later study: what the player
// did (inputs that act on the world, transactions, item requests, container use) and how the
// server answered (movement corrections with the inputs that led to them, teleports, knockback,
// hurt and death events, container and item responses, own health and food). Chunks, entity
// movement and plain walking inputs are left out, and a background goroutine does the writing,
// so recording costs next to nothing in game. Files go to <config dir>/recordings/.
type Recorder struct {
	*Base
	now func() time.Time

	mu      sync.Mutex
	dir     string
	path    string
	out     chan []byte
	done    chan struct{}
	start   time.Time
	lines   int
	dropped int
	recent  []recInput // ring of the latest inputs
	next    int
}

// recInput is one PlayerAuthInput, trimmed to what explains a correction.
type recInput struct {
	Tick  uint64     `json:"tick"`
	Pos   mgl32.Vec3 `json:"pos"`
	Delta mgl32.Vec3 `json:"delta"`
	Yaw   float32    `json:"yaw"`
	Pitch float32    `json:"pitch"`
	Flags []string   `json:"flags,omitempty"`
}

func init() { Register(func() Module { return NewRecorder() }) }

// NewRecorder returns a disabled Recorder.
func NewRecorder() *Recorder {
	return &Recorder{
		Base: NewBase("recorder", "Recorder", CatOther, "Records what you do and how the server answers (corrections, hits, containers) to a file, for finding lag and what the server allows."),
		now:  time.Now,
	}
}

func (m *Recorder) setConfigDir(dir string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if dir != "" {
		m.dir = filepath.Join(dir, "recordings")
	}
}

// Path is the file being written, "" when not recording.
func (m *Recorder) Path() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.path
}

func (m *Recorder) OnEnable(ctx Ctx, _ *World) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.out != nil {
		return nil
	}
	if m.dir == "" {
		return fmt.Errorf("recorder: no config directory")
	}
	if err := os.MkdirAll(m.dir, 0o700); err != nil {
		return err
	}
	m.start = m.now()
	m.path = filepath.Join(m.dir, m.start.Format("2006-01-02_150405")+".jsonl")
	f, err := os.OpenFile(m.path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		m.path = ""
		return err
	}
	m.out, m.done = make(chan []byte, recorderQueue), make(chan struct{})
	m.lines, m.dropped, m.recent, m.next = 0, 0, make([]recInput, 0, recorderRecent), 0
	go recorderWrite(f, m.out, m.done, recorderMaxBytes)
	if ctx != nil {
		_ = ctx.Say("§7Recording to " + m.path)
	}
	return nil
}

func (m *Recorder) OnDisable(Ctx, *World) error {
	m.stop()
	return nil
}

func (m *Recorder) sessionClose() { m.stop() }

// stop writes a closing line, then waits for the writer to drain and close the file.
func (m *Recorder) stop() {
	m.mu.Lock()
	out, done := m.out, m.done
	if out != nil {
		m.emitLocked("s", "end", map[string]any{"lines": m.lines, "dropped": m.dropped})
		m.out, m.done, m.path = nil, nil, ""
	}
	m.mu.Unlock()
	if out != nil {
		close(out)
		<-done
	}
}

// recorderWrite owns the file: it writes queued lines, flushes about once a second and stops
// writing (but keeps draining) past maxBytes.
func recorderWrite(f *os.File, in <-chan []byte, done chan<- struct{}, maxBytes int) {
	defer close(done)
	defer f.Close()
	w := bufio.NewWriterSize(f, 64<<10)
	defer w.Flush()
	defer func() {
		if r := recover(); r != nil {
			slog.Error("recovered panic", "goroutine", "recorder.write", "panic", r, "stack", string(debug.Stack()))
		}
	}()
	written := 0
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for {
		select {
		case line, ok := <-in:
			if !ok {
				return
			}
			if written+len(line) > maxBytes {
				continue
			}
			n, _ := w.Write(line)
			written += n
		case <-tick.C:
			_ = w.Flush()
		}
	}
}

// emitLocked queues one line; it never blocks the packet path. Callers hold m.mu.
func (m *Recorder) emitLocked(dir, typ string, fields map[string]any) {
	if m.out == nil {
		return
	}
	rec := map[string]any{"ms": m.now().Sub(m.start).Milliseconds(), "dir": dir, "type": typ}
	for k, v := range fields {
		rec[k] = v
	}
	line, err := json.Marshal(rec)
	if err != nil {
		return
	}
	select {
	case m.out <- append(line, '\n'):
		m.lines++
	default:
		m.dropped++
	}
}

func (m *Recorder) emit(dir, typ string, fields map[string]any) {
	m.mu.Lock()
	m.emitLocked(dir, typ, fields)
	m.mu.Unlock()
}

// recFlags are the input flags worth naming in the journal.
var recFlags = []struct {
	bit  int
	name string
}{
	{packet.InputFlagStartJumping, "start_jump"}, {packet.InputFlagJumpPressedRaw, "jump_press"},
	{packet.InputFlagStartSprinting, "start_sprint"}, {packet.InputFlagStartSneaking, "start_sneak"},
	{packet.InputFlagStartGliding, "start_glide"}, {packet.InputFlagStopGliding, "stop_glide"},
	{packet.InputFlagStartFlying, "start_fly"}, {packet.InputFlagStopFlying, "stop_fly"},
	{packet.InputFlagStartSwimming, "start_swim"}, {packet.InputFlagStartUsingItem, "start_use"},
	{packet.InputFlagPerformItemInteraction, "item_interaction"}, {packet.InputFlagPerformBlockActions, "block_actions"},
	{packet.InputFlagPerformItemStackRequest, "item_request"}, {packet.InputFlagMissedSwing, "missed_swing"},
	{packet.InputFlagHandledTeleport, "handled_teleport"},
}

func recFlagNames(f protocol.InputFlags) []string {
	if !f.Present() {
		return nil
	}
	var out []string
	for _, rf := range recFlags {
		if rf.bit < f.Len() && f.Load(rf.bit) {
			out = append(out, rf.name)
		}
	}
	return out
}

func (m *Recorder) OnClientPacket(_ Ctx, w *World, pk packet.Packet) (packet.Packet, bool) {
	switch p := pk.(type) {
	case *packet.PlayerAuthInput:
		in := recInput{Tick: p.Tick, Pos: p.Position, Delta: p.Delta, Yaw: p.Yaw, Pitch: p.Pitch, Flags: recFlagNames(p.InputData)}
		m.mu.Lock()
		if len(m.recent) < recorderRecent {
			m.recent = append(m.recent, in)
		} else {
			m.recent[m.next] = in
		}
		m.next = (m.next + 1) % recorderRecent
		if len(in.Flags) > 0 {
			fields := map[string]any{"input": in}
			if use, ok := p.ItemInteractionData.Value(); ok {
				fields["use"] = recUse(w, use)
			}
			if acts, ok := p.BlockActions.Value(); ok {
				fields["block_actions"] = acts
			}
			if req, ok := p.ItemStackRequest.Value(); ok {
				fields["item_request"] = recRequest(req)
			}
			m.emitLocked("c", "input", fields)
		}
		m.mu.Unlock()
	case *packet.InventoryTransaction:
		m.emit("c", "transaction", recTransaction(w, p))
	case *packet.ItemStackRequest:
		reqs := make([]map[string]any, len(p.Requests))
		for i, r := range p.Requests {
			reqs[i] = recRequest(r)
		}
		m.emit("c", "item_request", map[string]any{"requests": reqs})
	case *packet.ContainerClose:
		m.emit("c", "container_close", map[string]any{"window": p.WindowID, "server_side": p.ServerSide})
	case *packet.Interact:
		m.emit("c", "interact", map[string]any{"action": p.ActionType, "target": p.TargetEntityRuntimeID})
	case *packet.Animate:
		m.emit("c", "animate", map[string]any{"action": p.ActionType})
	case *packet.PlayerAction:
		m.emit("c", "player_action", map[string]any{"action": p.ActionType, "pos": p.BlockPosition, "face": p.BlockFace})
	case *packet.MobEquipment:
		m.emit("c", "equip", map[string]any{"slot": p.HotBarSlot, "window": p.WindowID, "item": itemLabelOf(w, p.NewItem)})
	}
	return pk, false
}

func (m *Recorder) OnServerPacket(_ Ctx, w *World, pk packet.Packet) (packet.Packet, bool) {
	self := w.Self.RuntimeID
	switch p := pk.(type) {
	case *packet.CorrectPlayerMovePrediction:
		m.mu.Lock()
		before := make([]recInput, 0, len(m.recent))
		for i := range m.recent { // oldest first
			before = append(before, m.recent[(m.next+i)%len(m.recent)])
		}
		m.emitLocked("s", "correction", map[string]any{"kind": p.PredictionType, "tick": p.Tick, "pos": p.Position,
			"delta": p.Delta, "on_ground": p.OnGround, "gliding": w.Self.Gliding, "inputs_before": before})
		m.mu.Unlock()
	case *packet.MovePlayer:
		if p.EntityRuntimeID == self {
			m.emit("s", "teleport", map[string]any{"pos": p.Position, "mode": p.Mode, "tick": p.Tick})
		}
	case *packet.SetActorMotion:
		if p.EntityRuntimeID == self {
			m.emit("s", "knockback", map[string]any{"velocity": p.Velocity, "tick": p.Tick})
		}
	case *packet.ActorEvent:
		switch p.EventType {
		case packet.ActorEventHurt, packet.ActorEventDeath:
			m.emit("s", "actor_event", map[string]any{"event": p.EventType, "entity": p.EntityRuntimeID, "self": p.EntityRuntimeID == self})
		}
	case *packet.UpdateAttributes:
		if p.EntityRuntimeID == self {
			vals := map[string]float32{}
			for _, a := range p.Attributes {
				switch a.Name {
				case "minecraft:health", "minecraft:player.hunger", "minecraft:absorption", "minecraft:player.saturation":
					vals[a.Name] = a.Value
				}
			}
			if len(vals) > 0 {
				m.emit("s", "attributes", map[string]any{"values": vals})
			}
		}
	case *packet.ContainerOpen:
		m.emit("s", "container_open", map[string]any{"window": p.WindowID, "kind": p.ContainerType, "pos": p.ContainerPosition})
	case *packet.ContainerClose:
		m.emit("s", "container_close", map[string]any{"window": p.WindowID, "server_side": p.ServerSide})
	case *packet.ItemStackResponse:
		out := make([]map[string]any, len(p.Responses))
		for i, r := range p.Responses {
			out[i] = map[string]any{"id": r.RequestID, "status": r.Status}
		}
		m.emit("s", "item_response", map[string]any{"responses": out})
	case *packet.SetActorLink:
		m.emit("s", "link", map[string]any{"ridden": p.EntityLink.RiddenEntityUniqueID, "rider": p.EntityLink.RiderEntityUniqueID, "link_type": p.EntityLink.Type})
	case *packet.Respawn:
		m.emit("s", "respawn", map[string]any{"pos": p.Position, "state": p.State})
	case *packet.ChangeDimension:
		m.emit("s", "dimension", map[string]any{"dimension": p.Dimension, "pos": p.Position})
	case *packet.Disconnect:
		m.emit("s", "disconnect", map[string]any{"reason": p.Reason, "message": p.Message})
	}
	return pk, false
}

func recUse(w *World, u protocol.UseItemTransactionData) map[string]any {
	return map[string]any{"action": u.ActionType, "trigger": u.TriggerType, "block": u.BlockPosition, "face": u.BlockFace,
		"slot": u.HotBarSlot, "item": itemLabelOf(w, u.HeldItem), "pos": u.Position, "clicked": u.ClickedPosition,
		"block_id": u.BlockRuntimeID, "prediction": u.ClientPrediction}
}

func recTransaction(w *World, p *packet.InventoryTransaction) map[string]any {
	out := map[string]any{"actions": len(p.Actions)}
	switch d := p.TransactionData.(type) {
	case *protocol.UseItemTransactionData:
		out["use"] = recUse(w, *d)
	case *protocol.UseItemOnEntityTransactionData:
		out["on_entity"] = map[string]any{"target": d.TargetEntityRuntimeID, "action": d.ActionType, "slot": d.HotBarSlot,
			"hand": d.Hand, "item": itemLabelOf(w, d.HeldItem), "pos": d.Position, "clicked": d.ClickedPosition}
	case *protocol.ReleaseItemTransactionData:
		out["release"] = map[string]any{"action": d.ActionType, "slot": d.HotBarSlot, "item": itemLabelOf(w, d.HeldItem), "head": d.HeadPosition}
	case *protocol.NormalTransactionData:
		out["normal"] = true
	case *protocol.MismatchTransactionData:
		out["mismatch"] = true
	}
	return out
}

// recRequest names each action of an item stack request by its Go type.
func recRequest(r protocol.ItemStackRequest) map[string]any {
	acts := make([]string, len(r.Actions))
	for i, a := range r.Actions {
		acts[i] = strings.TrimPrefix(fmt.Sprintf("%T", a), "*protocol.")
	}
	return map[string]any{"id": r.RequestID, "actions": acts}
}
