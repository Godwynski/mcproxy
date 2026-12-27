package hack

import (
	"slices"
	"testing"
	"time"

	"github.com/sandertv/gophertunnel/minecraft/protocol"

	"mcproxy/internal/clientpack"
	"mcproxy/internal/mcstructure"
)

// panelLook starts a manager with Game Look on, its panel in the game, beside the given modules.
func panelLook(t *testing.T, pack clientpack.Options, mods ...Module) (*Manager, *GameLook) {
	t.Helper()
	look := NewGameLook()
	look.SetPack(pack, "", nil)
	m := NewManager(&fakeCtx{}, testWorld(), "", append([]Module{look}, mods...))
	if err := m.SetEnabled(GameLookID, true); err != nil {
		t.Fatal(err)
	}
	return m, look
}

func panelLines(t *testing.T, m *Manager, look *GameLook) []string {
	t.Helper()
	for range panelEvery {
		m.tickOnce()
	}
	view, ok := look.Panel()
	if !ok {
		t.Fatal("no panel")
	}
	return view.Lines
}

func TestPanelWarnsAboutFoodAndWornGear(t *testing.T) {
	m, look := panelLook(t, wholeLook)
	w := m.World()
	w.Self.Health = 20
	w.ItemNames[90], w.ItemNames[91] = "minecraft:diamond_pickaxe", "minecraft:elytra"
	if got := panelLines(t, m, look); len(got) != 0 {
		t.Fatalf("healthy, fed and unarmed: %q", got)
	}

	worn := func(id int32, damage int) protocol.ItemInstance {
		it := item(id, 1)
		it.Stack.NBTData = map[string]any{"Damage": int32(damage)}
		return it
	}
	set := func(food float32, held, chest protocol.ItemInstance) {
		w.Self.Hunger, w.Self.HeldSlot = food, 0
		w.Inventory = []protocol.ItemInstance{held}
		w.Armour = []protocol.ItemInstance{{}, chest}
	}
	pick, wings := itemMaxDurability("minecraft:diamond_pickaxe"), itemMaxDurability("minecraft:elytra")

	set(7, worn(90, pick*8/10), worn(91, wings*8/10))
	if got := panelLines(t, m, look); len(got) != 0 {
		t.Fatalf("nothing is low yet: %q", got)
	}
	set(6, worn(90, pick-1), worn(91, wings-40))
	want := []string{"§cLow food: 6 of 20§r", "§eElytra: 40 uses left§r", "§eDiamond pickaxe: 1 use left§r"}
	if got := panelLines(t, m, look); !slices.Equal(got, want) {
		t.Fatalf("panel = %q, want %q", got, want)
	}

	w.Self.Dead = true
	if got := panelLines(t, m, look); len(got) != 0 {
		t.Fatalf("warned a dead player: %q", got)
	}
	w.Self.Dead = false
	if err := m.Set(GameLookID, "panel_extras", "off"); err != nil {
		t.Fatal(err)
	}
	if got := panelLines(t, m, look); len(got) != 0 {
		t.Fatalf("switched off, still %q", got)
	}
}

func TestPanelShowsTheRunningJob(t *testing.T) {
	chop, build := NewTreeChop(), NewAutoBuilder()
	m, look := panelLook(t, wholeLook, chop, build)
	if got := panelLines(t, m, look); len(got) != 0 {
		t.Fatalf("nothing runs, but the panel says %q", got)
	}
	chop.active = true
	build.job = &builderJob{State: "running"}
	build.blueprint = &mcstructure.Blueprint{Name: "hut"}
	if got := panelLines(t, m, look); !slices.Equal(got, []string{"AutoBuild", "TreeChop"}) {
		t.Fatalf("panel = %q", got)
	}
	chop.active, build.job = false, nil
	if got := panelLines(t, m, look); len(got) != 0 {
		t.Fatalf("the jobs are over, but the panel says %q", got)
	}
}

func TestPanelReadsTheJobStatus(t *testing.T) {
	m, look := panelLook(t, wholeLook, NewAutoMine())
	m.mu.Lock()
	defer m.mu.Unlock()
	am := m.byID["automine"].(*AutoMine)
	am.setEnabled(true)
	am.types.Value = "stone"
	m.followJobsLocked(time.Now())
	if got := look.jobLines(m.world); !slices.Equal(got, []string{"Auto Mine: 1 block type"}) {
		t.Fatalf("panel = %q", got)
	}
	m.jobs.runs["automine"].status = "Mining 4×4×4 · 30 left (90 mined)"
	if got := look.jobLines(m.world); !slices.Equal(got, []string{"Auto Mine 75% §a|||||||§8|||§r"}) {
		t.Fatalf("panel = %q", got)
	}
}

func TestPanelJobLine(t *testing.T) {
	for _, c := range []struct{ name, status, want string }{
		{"Area Mine", "Mining 5×5×5 · Quarry · 125 left (0 mined)", "Area Mine 0% §a§8||||||||||§r"},
		{"Area Mine", "0 left (125 mined)", "Area Mine 100% §a||||||||||§8§r"},
		{"Tunnel", "42 of 200 blocks", "Tunnel 21% §a||§8||||||||§r"},
		{"Tunnel", "9 of 0 blocks", "Tunnel: 9 of 0 blocks"},
		{"Move", "", "Move"},
		{"Elytra flight", "§aGliding§r · 32 b/s", "Elytra flight: Gliding"},
		{"Tunnel", "Tunnel: going home", "Tunnel: going home"},
		{"Move", "Walking to a place with a very long name indeed", "Move: Walking to a place with a very…"},
	} {
		done, total := jobProgress(c.status)
		if got := panelJobLine(c.name, c.status, done, total); got != c.want {
			t.Errorf("%q: %q, want %q", c.status, got, c.want)
		}
	}
	if got := panelJobLine("AutoBuild", "", 15, 10); got != "AutoBuild 100% §a||||||||||§8§r" {
		t.Errorf("more done than there is: %q", got)
	}
}

func TestPanelPlaceIsTheOneTheGameHas(t *testing.T) {
	top := wholeLook
	top.PanelSpot = "top"
	m, look := panelLook(t, top) // the setting says left, but the game still has the pack from before
	panelLines(t, m, look)
	if view, _ := look.Panel(); !view.Top {
		t.Fatal("laid out for the side, but the game draws it at the top")
	}
	none := wholeLook
	none.HUDPanel, none.PanelSpot, none.PanelSize = false, "", ""
	m, look = panelLook(t, none)
	m.tickOnce()
	if _, ok := look.Panel(); ok {
		t.Fatal("a panel the game does not have")
	}
}
