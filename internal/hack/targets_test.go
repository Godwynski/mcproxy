package hack

import (
	"strings"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func TestTargetCheckboxesCombineIndependently(t *testing.T) {
	w := testWorld()
	spawnPlayer(w, 2, "Alex", mgl32.Vec3{0, 65.62, 2})
	spawnMob(w, 3, "minecraft:zombie", mgl32.Vec3{0, 64, 2})
	spawnMob(w, 4, "minecraft:cow", mgl32.Vec3{0, 64, 2})
	spawnMob(w, 5, "minecraft:item", mgl32.Vec3{0, 64, 2})
	player, zombie, cow, item := w.Entities[2], w.Entities[3], w.Entities[4], w.Entities[5]

	f := NewBase("t", "T", CatRender, "").richTargetSettings(targetOpts{rangeDef: 6, rangeMin: 1, rangeMax: 12, rangeStep: 0.5})
	for mask := 0; mask < 8; mask++ {
		f.players.Value, f.hostile.Value, f.passive.Value = mask&1 != 0, mask&2 != 0, mask&4 != 0
		if got := f.match(player); got != f.players.Value {
			t.Fatalf("mask %03b: player = %v", mask, got)
		}
		if got := f.match(zombie); got != f.hostile.Value {
			t.Fatalf("mask %03b: zombie = %v (hostile box %v)", mask, got, f.hostile.Value)
		}
		if got := f.match(cow); got != f.passive.Value {
			t.Fatalf("mask %03b: cow = %v (passive box %v)", mask, got, f.passive.Value)
		}
		if f.match(item) {
			t.Fatalf("mask %03b: a dropped item matched a mob filter", mask)
		}
	}
}

func TestPruneDeadForgetsRemovedEntities(t *testing.T) {
	w := testWorld()
	spawnMob(w, 3, "minecraft:zombie", mgl32.Vec3{0, 64, 2})
	dead := map[uint64]bool{3: true, 77: true} // 77 already left the world
	pruneDead(dead, w)
	if !dead[3] || len(dead) != 1 {
		t.Fatalf("dead = %v, want only the zombie still in the world", dead)
	}
}

func TestTargetFilterFOVBoundaries(t *testing.T) {
	resetFriendsForTest(t)

	w := testWorld() // self eyes at (0, 65.62, 0), yaw=0, pitch=0 -> looks along +Z
	w.ObserveClient(authInput(mgl32.Vec3{0, 65.62, 0}, 1))

	// Entity directly ahead (+Z): angle ~0 deg.
	spawnMob(w, 10, "minecraft:zombie", mgl32.Vec3{0, 64.72, 3.0})
	// Entity at ~40 deg off crosshair: inside 90 deg FOV (half=45), outside 60 deg FOV (half=30).
	spawnMob(w, 11, "minecraft:zombie", mgl32.Vec3{2.0, 64.72, 2.4})
	// Entity directly behind (-Z): angle ~180 deg.
	spawnMob(w, 12, "minecraft:zombie", mgl32.Vec3{0, 64.72, -3.0})

	b := NewBase("test", "Test", CatCombat, "")
	f := b.richTargetSettings(targetOpts{
		players: false, hostile: true, passive: false,
		rangeDef: 10, rangeMin: 1, rangeMax: 20, rangeStep: 1,
		ignoreFriends: true,
	})

	// Default FOV = 360 (off): all 3 match.
	if got := f.selectTargets(w, nil); len(got) != 3 {
		t.Fatalf("fov=360: got %d targets, want 3", len(got))
	}

	// FOV = 180 (half = 90 deg): front + 40 deg match, behind excluded.
	_ = f.fov.Set("180")
	got := f.selectTargets(w, nil)
	if len(got) != 2 {
		t.Fatalf("fov=180: got %d targets, want 2", len(got))
	}
	for _, e := range got {
		if e.RuntimeID == 12 {
			t.Fatalf("fov=180 should exclude behind entity 12")
		}
	}

	// FOV = 90 (half = 45 deg): front + 40 deg match.
	_ = f.fov.Set("90")
	if got := f.selectTargets(w, nil); len(got) != 2 {
		t.Fatalf("fov=90: got %d targets, want 2", len(got))
	}

	// FOV = 60 (half = 30 deg): only front entity 10 matches.
	_ = f.fov.Set("60")
	got = f.selectTargets(w, nil)
	if len(got) != 1 || got[0].RuntimeID != 10 {
		t.Fatalf("fov=60: got %v, want only rt 10", got)
	}
}

func TestTargetFilterPriorityModes(t *testing.T) {
	resetFriendsForTest(t)

	w := testWorld() // looking along +Z
	w.ObserveClient(authInput(mgl32.Vec3{0, 65.62, 0}, 1))

	// rt 10: closest (1.5m), high health (20), off-axis (90 deg, +X).
	spawnMob(w, 10, "minecraft:zombie", mgl32.Vec3{1.5, 64.72, 0})
	w.Entities[10].Health = 20
	// rt 11: medium (2.5m), lowest health (4), off-axis (45 deg).
	spawnMob(w, 11, "minecraft:zombie", mgl32.Vec3{1.8, 64.72, 1.8})
	w.Entities[11].Health = 4
	// rt 12: farthest (3.2m), unknown health (0), dead-center on crosshair (0 deg, +Z).
	spawnMob(w, 12, "minecraft:zombie", mgl32.Vec3{0, 64.72, 3.2})
	w.Entities[12].Health = 0

	b := NewBase("test", "Test", CatCombat, "")
	f := b.richTargetSettings(targetOpts{
		players: false, hostile: true, passive: false,
		rangeDef: 5, rangeMin: 1, rangeMax: 10, rangeStep: 1,
		ignoreFriends: true,
	})

	// Default: closest -> 10, 11, 12.
	got := f.selectTargets(w, nil)
	if len(got) != 3 || got[0].RuntimeID != 10 || got[1].RuntimeID != 11 || got[2].RuntimeID != 12 {
		t.Fatalf("priority=closest got [%d %d %d], want [10 11 12]", got[0].RuntimeID, got[1].RuntimeID, got[2].RuntimeID)
	}

	// lowest_health -> 11 (hp=4), 10 (hp=20), 12 (unknown hp=0 last).
	if err := f.priority.Set("lowest_health"); err != nil {
		t.Fatal(err)
	}
	got = f.selectTargets(w, nil)
	if got[0].RuntimeID != 11 || got[1].RuntimeID != 10 || got[2].RuntimeID != 12 {
		t.Fatalf("priority=lowest_health got [%d %d %d], want [11 10 12]", got[0].RuntimeID, got[1].RuntimeID, got[2].RuntimeID)
	}

	// crosshair -> 12 (0 deg), 11 (~45 deg), 10 (90 deg).
	if err := f.priority.Set("crosshair"); err != nil {
		t.Fatal(err)
	}
	got = f.selectTargets(w, nil)
	if got[0].RuntimeID != 12 || got[1].RuntimeID != 11 || got[2].RuntimeID != 10 {
		t.Fatalf("priority=crosshair got [%d %d %d], want [12 11 10]", got[0].RuntimeID, got[1].RuntimeID, got[2].RuntimeID)
	}
}

func TestTargetFilterBlacklistParsingAndMatching(t *testing.T) {
	resetFriendsForTest(t)

	w := testWorld()
	spawnMob(w, 10, "minecraft:zombie", mgl32.Vec3{0, 64, 2})
	spawnMob(w, 11, "minecraft:skeleton", mgl32.Vec3{0, 64, 2.5})
	spawnMob(w, 12, "minecraft:creeper", mgl32.Vec3{0, 64, 3})
	w.Entities[12].Name = "PetCreeper"
	spawnPlayer(w, 13, "AdminUser", mgl32.Vec3{0, 65.62, 2.2})

	b := NewBase("test", "Test", CatCombat, "")
	f := b.richTargetSettings(targetOpts{
		players: true, hostile: true, passive: true,
		rangeDef: 10, rangeMin: 1, rangeMax: 20, rangeStep: 1,
		ignoreFriends: true,
	})

	// Comma-separated with spaces, empty tokens, mixed case, short & full IDs, and display names.
	_ = f.blacklist.Set("  zombie , , minecraft:skeleton , petcreeper , ADMINUSER ")
	got := f.selectTargets(w, nil)
	if len(got) != 0 {
		t.Fatalf("expected all 4 blacklisted entities excluded, got %d", len(got))
	}

	// Only blacklist creeper by name -> zombie, skeleton, AdminUser remain.
	_ = f.blacklist.Set("PetCreeper")
	got = f.selectTargets(w, nil)
	if len(got) != 3 {
		t.Fatalf("expected 3 remaining targets, got %d", len(got))
	}
	for _, e := range got {
		if e.RuntimeID == 12 {
			t.Fatalf("PetCreeper should be blacklisted")
		}
	}
}

func TestKillAuraAndRadarUseRicherTargeting(t *testing.T) {
	resetFriendsForTest(t)

	w := testWorld()
	w.ObserveClient(authInput(mgl32.Vec3{0, 65.62, 0}, 1))

	// Closer high-HP zombie behind player, farther low-HP skeleton in front.
	spawnMob(w, 10, "minecraft:zombie", mgl32.Vec3{0, 64.72, -1.5})
	w.Entities[10].Health = 20
	spawnMob(w, 11, "minecraft:skeleton", mgl32.Vec3{0, 64.72, 2.5})
	w.Entities[11].Health = 5

	ka := NewKillAura()
	ka.setEnabled(true)
	_ = ka.cps.Set("20")
	_ = ka.who.fov.Set("90")
	ctx := &fakeCtx{}
	_ = ka.OnTick(ctx, w)
	txs := sentTo[*packet.InventoryTransaction](ctx.toServer)
	if len(txs) != 1 || txs[0].TransactionData.(*protocol.UseItemOnEntityTransactionData).TargetEntityRuntimeID != 11 {
		t.Fatalf("KillAura with fov=90 should only hit front skeleton (11), got %v", txs)
	}

	// Radar with range=20 and blacklist="skeleton" should only report zombie.
	rad := NewRadar()
	rad.setEnabled(true)
	_ = rad.interval.Set("1")
	_ = rad.who.rng.Set("20")
	_ = rad.who.blacklist.Set("skeleton")
	ctx = &fakeCtx{}
	for range 20 {
		_ = rad.OnTick(ctx, w)
	}
	if len(ctx.said) != 1 || !strings.Contains(ctx.said[0], "zombie") || strings.Contains(ctx.said[0], "skeleton") {
		t.Fatalf("Radar blacklist failed: %v", ctx.said)
	}
}
