package hack

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// readJournal parses a finished recording into its lines.
func readJournal(t *testing.T, path string) []map[string]any {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var out []map[string]any
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	for sc.Scan() {
		var m map[string]any
		if err := json.Unmarshal(sc.Bytes(), &m); err != nil {
			t.Fatalf("bad line %q: %v", sc.Text(), err)
		}
		out = append(out, m)
	}
	return out
}

func recInputPk(tick uint64, y float32, flags ...int) *packet.PlayerAuthInput {
	p := &packet.PlayerAuthInput{Tick: tick, Position: mgl32.Vec3{0, y, 0}, InputData: protocol.NewInputFlags(packet.InputFlagCount)}
	for _, f := range flags {
		p.InputData.Set(f)
	}
	return p
}

func startRecorder(t *testing.T) (*Recorder, *World, *fakeCtx) {
	t.Helper()
	m, w, ctx := NewRecorder(), testWorld(), &fakeCtx{}
	m.setConfigDir(t.TempDir())
	clock := time.Date(2026, 12, 18, 21, 0, 0, 0, time.UTC)
	m.now = func() time.Time { clock = clock.Add(10 * time.Millisecond); return clock }
	if err := m.OnEnable(ctx, w); err != nil {
		t.Fatal(err)
	}
	return m, w, ctx
}

func TestRecorderJournalsActionsAndServerAnswers(t *testing.T) {
	m, w, ctx := startRecorder(t)
	path := m.Path()
	if !strings.HasPrefix(filepath.Base(path), "2026-12-18_210000") || filepath.Base(filepath.Dir(path)) != "recordings" {
		t.Fatalf("recording path %q", path)
	}
	if said := ctx.saidCopy(); len(said) != 1 || !strings.Contains(said[0], path) {
		t.Fatalf("player was told %v, want the file path", said)
	}

	m.OnClientPacket(ctx, w, recInputPk(1, 70))                               // plain walking: not written
	m.OnClientPacket(ctx, w, recInputPk(2, 69, packet.InputFlagStartGliding)) // acts: written
	m.OnClientPacket(ctx, w, &packet.InventoryTransaction{TransactionData: &protocol.UseItemOnEntityTransactionData{
		TargetEntityRuntimeID: 9, ActionType: protocol.UseItemOnEntityActionAttack, Position: mgl32.Vec3{1, 2, 3}}})
	m.OnServerPacket(ctx, w, &packet.ActorEvent{EntityRuntimeID: 9, EventType: packet.ActorEventHurt})
	m.OnServerPacket(ctx, w, &packet.ActorEvent{EntityRuntimeID: 9, EventType: packet.ActorEventFeed}) // noise: not written
	m.OnServerPacket(ctx, w, &packet.CorrectPlayerMovePrediction{PredictionType: packet.PredictionTypePlayer, Tick: 2, Position: mgl32.Vec3{0, 60, 0}})
	m.OnServerPacket(ctx, w, &packet.LevelChunk{}) // chunks: not written
	if err := m.OnDisable(ctx, w); err != nil {
		t.Fatal(err)
	}
	if m.Path() != "" {
		t.Fatal("still recording after disable")
	}

	lines := readJournal(t, path)
	var types []string
	for _, l := range lines {
		types = append(types, l["type"].(string))
	}
	if got := strings.Join(types, ","); got != "input,transaction,actor_event,correction,end" {
		t.Fatalf("journal types = %s", got)
	}
	if flags := lines[0]["input"].(map[string]any)["flags"].([]any); len(flags) != 1 || flags[0] != "start_glide" {
		t.Fatalf("input flags = %v", flags)
	}
	hit := lines[1]["on_entity"].(map[string]any)
	if hit["target"] != float64(9) || hit["action"] != float64(protocol.UseItemOnEntityActionAttack) {
		t.Fatalf("attack recorded as %v", hit)
	}
	before := lines[3]["inputs_before"].([]any)
	if len(before) != 2 || before[0].(map[string]any)["tick"] != float64(1) || before[1].(map[string]any)["tick"] != float64(2) {
		t.Fatalf("correction context = %v, want inputs 1 then 2 (walking included)", before)
	}
	if end := lines[4]; end["lines"] != float64(4) || end["dropped"] != float64(0) {
		t.Fatalf("end line = %v", end)
	}
	if lines[0]["ms"].(float64) >= lines[4]["ms"].(float64) {
		t.Fatal("timestamps do not increase")
	}
}

// A packet field that shares a name with the line's own keys (a link's "type") must not
// overwrite them: the 2026-12-18 Realm recording had link lines whose type read 1 or 2.
func TestRecorderLinkKeepsItsLineTypeAndLinkKind(t *testing.T) {
	m, w, ctx := startRecorder(t)
	path := m.Path()
	m.OnServerPacket(ctx, w, &packet.SetActorLink{EntityLink: protocol.EntityLink{
		RiddenEntityUniqueID: 5, RiderEntityUniqueID: 6, Type: protocol.EntityLinkRider}})
	_ = m.OnDisable(ctx, w)
	link := readJournal(t, path)[0]
	if link["type"] != "link" || link["dir"] != "s" {
		t.Fatalf("link line = %v, want type link from the server", link)
	}
	if link["link_type"] != float64(protocol.EntityLinkRider) || link["rider"] != float64(6) || link["ridden"] != float64(5) {
		t.Fatalf("link details = %v", link)
	}
}

func TestRecorderKeepsOnlyTheLatestInputsOldestFirst(t *testing.T) {
	m, w, ctx := startRecorder(t)
	path := m.Path()
	for tick := uint64(1); tick <= recorderRecent+5; tick++ {
		m.OnClientPacket(ctx, w, recInputPk(tick, 70))
	}
	m.OnServerPacket(ctx, w, &packet.CorrectPlayerMovePrediction{PredictionType: packet.PredictionTypePlayer})
	_ = m.OnDisable(ctx, w)
	before := readJournal(t, path)[0]["inputs_before"].([]any)
	if len(before) != recorderRecent {
		t.Fatalf("%d inputs kept, want %d", len(before), recorderRecent)
	}
	for i, in := range before {
		if want := float64(6 + i); in.(map[string]any)["tick"] != want {
			t.Fatalf("input %d has tick %v, want %v", i, in.(map[string]any)["tick"], want)
		}
	}
}

func TestRecorderNeedsAConfigDirectory(t *testing.T) {
	m := NewRecorder()
	if err := m.OnEnable(&fakeCtx{}, testWorld()); err == nil {
		t.Fatal("enabled without anywhere to write")
	}
	m.OnServerPacket(&fakeCtx{}, testWorld(), &packet.ActorEvent{EventType: packet.ActorEventHurt}) // must not panic
	if err := m.OnDisable(&fakeCtx{}, testWorld()); err != nil {
		t.Fatal(err)
	}
}

func TestRecorderDropsInsteadOfBlockingWhenTheWriterFallsBehind(t *testing.T) {
	m := NewRecorder()
	m.out = make(chan []byte) // nobody reads it
	m.start = time.Now()
	done := make(chan struct{})
	go func() {
		for i := 0; i < 50; i++ {
			m.emit("s", "actor_event", nil)
		}
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("emit blocked the packet path")
	}
	if m.dropped != 50 || m.lines != 0 {
		t.Fatalf("dropped %d, lines %d", m.dropped, m.lines)
	}
}

func TestRecorderWriterStopsAtTheSizeCap(t *testing.T) {
	path := filepath.Join(t.TempDir(), "cap.jsonl")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	in, done := make(chan []byte, 10), make(chan struct{})
	go recorderWrite(f, in, done, 25)
	for i := 0; i < 5; i++ {
		in <- []byte("0123456789\n") // 11 bytes each: only two fit in 25
	}
	close(in)
	<-done
	data, _ := os.ReadFile(path)
	if len(data) != 22 {
		t.Fatalf("wrote %d bytes, want 22", len(data))
	}
}

func TestRecorderItemStackRequestHandlesNilAction(t *testing.T) {
	m, w, ctx := startRecorder(t)
	path := m.Path()
	m.OnClientPacket(ctx, w, &packet.ItemStackRequest{
		Requests: []protocol.ItemStackRequest{
			{
				RequestID: 42,
				Actions: []protocol.StackRequestAction{
					nil,
					&protocol.TakeStackRequestAction{},
				},
			},
		},
	})
	_ = m.OnDisable(ctx, w)

	lines := readJournal(t, path)
	if len(lines) < 1 || lines[0]["type"] != "item_request" {
		t.Fatalf("unexpected journal: %v", lines)
	}
	reqs := lines[0]["requests"].([]any)
	acts := reqs[0].(map[string]any)["actions"].([]any)
	if len(acts) != 2 || acts[0] != "<nil>" || acts[1] != "TakeStackRequestAction" {
		t.Fatalf("actions = %v, want [<nil> TakeStackRequestAction]", acts)
	}
}
