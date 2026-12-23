package hack

import (
	"regexp"
	"strings"
	"testing"
	"time"

	"mcproxy/internal/miner"
)

// The launcher shows these lines as they are, so they must read like sentences, not like a log.
var rawStatus = regexp.MustCompile(`\w=|\[|packet-|%!`)

func TestMinerStatusReadsLikeWords(t *testing.T) {
	m := NewDiamondMiner()
	if got := m.statusLine(nil); got != "Diamond Miner is off" {
		t.Fatalf("off: %q", got)
	}
	m.setEnabled(true)
	m.startTime = time.Now().Add(-6 * time.Minute)
	m.blocksBroken = 1
	for state := range minerStateText {
		m.state = state
		for _, code := range []string{"", "low-health", "packet-resync(1/3)", "keys-fallback(retries-exhausted)", "drop-junk", "edge-center"} {
			m.sv.recoveryReason = code
			if got := m.statusLine(nil); rawStatus.MatchString(got) || !strings.Contains(got, "1 block dug in 6 min") {
				t.Errorf("state %v, %q: %q", state, code, got)
			}
		}
	}
	m.sv.recoveryReason = ""
	m.state = minerStateMining
	m.sv.recoveryReason = "low-health" // halting on low health: it does not go on by itself, so it must not say so
	m.halt(&fakeCtx{}, testWorld(), "low health: 9 of 20, and Min Health is 10")
	if got := m.statusLine(nil); got != "Stopped: low health: 9 of 20, and Min Health is 10 · 1 block dug in 6 min" {
		t.Errorf("stopped on low health: %q", got)
	}
	m.halt(&fakeCtx{}, testWorld(), "player died") // the first reason is the one that matters
	if got := m.statusLine(nil); !strings.HasPrefix(got, "Stopped: low health") {
		t.Errorf("after a second stop: %q", got)
	}
	m.state = minerStateMining
	m.halt(&fakeCtx{}, testWorld(), "area cleared (60 blocks mined)")
	if got := m.statusLine(nil); !strings.HasPrefix(got, "Area cleared (60 blocks mined) · ") {
		t.Errorf("finished: %q", got)
	}
	_ = m.OnEnable(&fakeCtx{}, testWorld())
	if got := m.statusLine(nil); strings.Contains(got, "low health") || strings.Contains(got, "cleared") {
		t.Errorf("started again: %q", got)
	}
	m.startTime, m.blocksBroken = time.Now().Add(-6*time.Minute), 1
	m.sv.recoveryReason = ""
	m.state, m.pauseReason = minerStatePaused, minerPausePlayer
	if got := m.statusLine(nil); got != "Paused, a player is near · 1 block dug in 6 min" {
		t.Errorf("paused: %q", got)
	}
}

func TestAreaMineSaysHowLongIsLeft(t *testing.T) {
	m := NewDiamondMiner()
	m.setEnabled(true)
	m.state = minerStateMining
	m.area.setCorners(miner.Pos{}, miner.Pos{X: 15, Y: 13, Z: 15}, 0)
	m.area.active, m.area.left = true, 900
	m.startTime = time.Now().Add(-2 * time.Minute)

	w := testWorld()
	if got := m.statusLine(w); strings.Contains(got, "diamond") {
		t.Errorf("clearing an area with no diamonds found: %q", got)
	}
	w.PickedUp = map[string]int{"minecraft:diamond": 2}
	if got := m.statusLine(w); !strings.Contains(got, "2 diamonds") {
		t.Errorf("diamonds found while clearing: %q", got)
	}

	m.blocksBroken = 10 // too early to tell
	if got, _ := m.areaLiveSummary(nil); strings.Contains(got, "to go") {
		t.Errorf("guesses from 10 blocks: %q", got)
	}
	m.blocksBroken = 300
	if got, _ := m.areaLiveSummary(nil); !strings.HasSuffix(got, "900 left (300 mined) · about 6 min to go") {
		t.Errorf("got %q", got)
	}
	// Every mined block counts down at once, not at the next scan.
	m.ores.Add(miner.Pos{X: 1})
	m.ores.Add(miner.Pos{X: 2})
	m.onBlockBroken(miner.Pos{X: 1})
	if m.area.left != 1 {
		t.Errorf("left = %d after mining one of two", m.area.left)
	}
	m.area.left = 0
	if got, _ := m.areaLiveSummary(nil); strings.Contains(got, "to go") {
		t.Errorf("nothing left, but %q", got)
	}
}

func TestRoughTime(t *testing.T) {
	for d, want := range map[time.Duration]string{
		0: "0 s", 40 * time.Second: "40 s", 58 * time.Second: "1 min", 6*time.Minute + 20*time.Second: "6 min",
		59*time.Minute + 45*time.Second: "1 h 0 min", 80 * time.Minute: "1 h 20 min",
	} {
		if got := roughTime(d); got != want {
			t.Errorf("%v: %q, want %q", d, got, want)
		}
	}
}

func TestTunnelStatusReadsLikeWords(t *testing.T) {
	m := NewAutoTunnel()
	m.dir = miner.Pos{X: -1}
	m.advanced, m.blocksDug, m.haltReason, m.statusNote = 37, 74, "out of light", "out of light"
	if got := m.statusLine(nil); got != "Tunnel is off · 37 blocks long · 74 dug · out of light" {
		t.Errorf("off: %q", got)
	}
	m.setEnabled(true)
	m.state, m.statusNote, m.length.Value, m.detours, m.debrisMode, m.debrisMined = tunnelStateActive, "", 100, 1, true, 2
	if got := m.statusLine(nil); got != "Tunneling west · 37 of 100 blocks · 74 dug · 2 Ancient Debris · 1 detour" {
		t.Errorf("active: %q", got)
	}
	for _, st := range []tunnelState{tunnelStateRetreat, tunnelStateHome} {
		m.state = st
		if got := m.statusLine(nil); rawStatus.MatchString(got) {
			t.Errorf("%v: %q", st, got)
		}
	}
	for short, want := range map[string]string{"ne": "northeast", "nw": "northwest", "se": "southeast", "sw": "southwest", "east": "east"} {
		if got := compassWord(short); got != want {
			t.Errorf("%s: %s", short, got)
		}
	}
}

func TestSurfaceStatusReadsLikeWords(t *testing.T) {
	m := NewSurface()
	if got := m.statusLine(nil); got != "Surface is off." {
		t.Errorf("off: %q", got)
	}
}

// A stopped run keeps its own numbers: time passing and diamonds found later belong to something else.
func TestStoppedMinerKeepsItsNumbers(t *testing.T) {
	for name, stop := range map[string]func(*DiamondMiner, *World){
		"halted":     func(m *DiamondMiner, w *World) { m.halt(nil, w, "stopped") },
		"turned off": func(m *DiamondMiner, w *World) { _ = m.OnDisable(&fakeCtx{}, w); m.setEnabled(false) },
	} {
		t.Run(name, func(t *testing.T) {
			m, w := NewDiamondMiner(), testWorld()
			m.setEnabled(true)
			_ = m.OnEnable(&fakeCtx{}, w)
			m.startTime = time.Now().Add(-6 * time.Minute)
			m.blocksBroken = 9
			w.PickedUp = map[string]int{"minecraft:diamond": 1}
			stop(m, w)
			want := m.statusLine(w)
			if !strings.Contains(want, "1 diamond ·") {
				t.Fatalf("after stopping: %q", want)
			}
			w.PickedUp["minecraft:diamond"] = 5
			m.endTime, m.startTime = m.endTime.Add(-time.Hour), m.startTime.Add(-time.Hour)
			if got := m.statusLine(w); got != want {
				t.Fatalf("an hour later: %q, want %q", got, want)
			}
			_ = m.OnEnable(&fakeCtx{}, w)
			if got := m.statusLine(w); !strings.Contains(got, "0 diamonds · 0 blocks dug") {
				t.Fatalf("new run: %q", got)
			}
		})
	}
}

func TestPlainName(t *testing.T) {
	for in, want := range map[string]string{"minecraft:stone_bricks": "stone bricks", "lava": "lava", "": ""} {
		if got := plainName(in); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
}
