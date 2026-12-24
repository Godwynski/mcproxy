package main

import (
	"fmt"
	"os"
	"strings"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// throwCase is one throw or shot of the throws case.
type throwCase struct {
	item   string
	charge int // ticks held before letting go, 0 = thrown at once
	pitch  float32
	how    string // "", "walk", "sneak" or "water": a pool from x = 4
}

var throwCases = []throwCase{
	{"ender_pearl", 0, 0, ""}, {"ender_pearl", 0, -30, ""}, {"ender_pearl", 0, -30, "walk"}, {"ender_pearl", 0, 0, "sneak"}, {"ender_pearl", 0, 5, "water"},
	{"snowball", 0, -30, ""}, {"snowball", 0, 5, "water"}, {"egg", 0, -30, ""},
	{"splash_potion", 0, 0, ""}, {"splash_potion", 0, -30, ""}, {"splash_potion", 0, -60, ""}, {"splash_potion", 0, 30, ""}, {"lingering_potion", 0, -30, ""},
	{"experience_bottle", 0, -30, ""}, {"experience_bottle", 0, 0, ""}, {"wind_charge", 0, -30, ""}, {"wind_charge", 0, 0, ""},
	{"trident", 20, -30, ""}, {"trident", 20, 5, "water"}, {"bow", 10, -30, ""}, {"bow", 25, -30, ""}, {"bow", 25, 5, "water"}, {"crossbow", 30, -30, ""},
}

// throws throws and shoots everything a player can and prints how it really flies. ITEM=<part of a name>
// or the word for how (walk, sneak, water) picks some. With -proxy it also compares the landing that the
// Trajectory module draws with the real one, on throws that stay on the platform.
func (b *bench) throws() {
	if b.proxy != nil {
		b.landings()
		return
	}
	for _, c := range throwCases {
		if !strings.Contains(c.item+" "+c.how, os.Getenv("ITEM")) {
			continue
		}
		setup := []string{fmt.Sprintf("replaceitem entity %q slot.hotbar 0 %s", b.name, c.item), fmt.Sprintf("replaceitem entity %q slot.hotbar 1 arrow 64", b.name)}
		if c.how == "water" {
			setup = append(setup, "fill 4 150 -3 20 153 3 glass", "fill 5 150 -2 19 153 2 water", "fill 4 151 -2 4 153 2 air")
		}
		b.arena(setup...)
		b.mu.Lock()
		b.thrown, b.pitch, b.sneak = nil, c.pitch, c.how == "sneak"
		b.mu.Unlock()
		if c.how == "walk" {
			b.stroll(b.eye[0] + 3)
			b.walking = true
		} else {
			b.idle(4)
		}
		start := b.eye
		if c.item == "crossbow" { // the first use loads it, the second shoots
			b.useItem(c.charge, protocol.ReleaseItemActionConsume)
			b.idle(5)
			fmt.Printf("  crossbow after loading: %v\n", b.slot(0).Stack.NBTData)
			start = b.eye
		}
		b.useItem(max(c.charge, 1), protocol.ReleaseItemActionRelease)
		b.idle(16)
		b.mu.Lock()
		b.pitch, b.sneak, b.walking = 0, false, false
		if a := b.thrown; a == nil {
			fmt.Printf("  %-18s pitch %3.0f: nothing flew\n", c.item, c.pitch)
		} else {
			fmt.Printf("  %-18s charge %2d pitch %3.0f %s: from %.3f speed %.3f %.3f\n     ", c.item, c.charge, c.pitch, c.how, a.born.Sub(start), a.vel.Len(), a.vel)
			for _, p := range a.path {
				fmt.Printf(" %.1f:%.2f,%.2f", p.at.Sub(a.seen).Seconds()*20, p.pos[0]-start[0], p.pos[1]-start[1])
			}
			fmt.Println()
		}
		b.mu.Unlock()
	}
}

// landings throws with the Trajectory module on: the drawn landing must be where the thing comes down.
func (b *bench) landings() {
	b.idle(40) // the session needs a moment after the join
	if err := b.proxy.RunCommand(".t trajectory on"); err != nil {
		fmt.Println("  ", err)
	}
	for _, c := range []throwCase{
		{"ender_pearl", 0, 0, ""}, {"ender_pearl", 0, -8, ""}, {"ender_pearl", 0, 20, "sneak"}, {"ender_pearl", 0, 0, "wall"}, {"snowball", 0, -5, ""}, {"egg", 0, 10, ""},
		{"splash_potion", 0, -20, ""}, {"experience_bottle", 0, 40, ""}, {"wind_charge", 0, 15, ""}, {"trident", 20, 5, ""}, {"bow", 25, 5, ""}, {"bow", 25, 0, "wall"},
	} {
		setup := []string{fmt.Sprintf("replaceitem entity %q slot.hotbar 0 %s", b.name, c.item), fmt.Sprintf("replaceitem entity %q slot.hotbar 1 arrow 64", b.name)}
		setup = append(setup, fmt.Sprintf("effect %q instant_health 1 10 true", b.name)) // a pearl hurts, the fourth kills
		if c.how == "wall" {
			setup = append(setup, "fill 9 150 -3 9 156 3 stone")
		}
		b.arena(setup...)
		b.mu.Lock() // promised stays: an unchanged landing is not sent again
		b.thrown, b.teleport, b.pitch, b.sneak = nil, nil, c.pitch, c.how == "sneak"
		b.mu.Unlock()
		b.idle(6)
		b.mu.Lock()
		promised := b.promised
		b.mu.Unlock()
		b.useItem(max(c.charge, 1), protocol.ReleaseItemActionRelease)
		b.idle(20)
		b.mu.Lock()
		b.pitch, b.sneak = 0, false
		if a := b.thrown; a == nil || len(a.path) == 0 {
			fmt.Printf("  %-18s pitch %3.0f %-5s: nothing flew\n", c.item, c.pitch, c.how)
		} else {
			last := a.path[len(a.path)-1].pos
			fmt.Printf("  %-18s pitch %3.0f %-5s: drawn at %.2f, last seen at %.2f", c.item, c.pitch, c.how, promised, last)
			if b.teleport != nil {
				fmt.Printf(", player moved to %.2f", b.teleport.Sub(mgl32.Vec3{0, 1.62, 0}))
			}
			fmt.Println()
		}
		b.mu.Unlock()
	}
}

// isThrown reports whether an actor is something a player threw or shot.
func isThrown(typ string) bool {
	switch strings.TrimPrefix(typ, "minecraft:") {
	case "ender_pearl", "snowball", "egg", "splash_potion", "lingering_potion", "xp_bottle", "wind_charge_projectile", "thrown_trident", "arrow":
		return true
	}
	return false
}

// pose adds what the throws case holds down to an input.
func (b *bench) pose(in *packet.PlayerAuthInput) {
	in.Pitch = b.pitch
	if b.sneak {
		in.InputData.Set(packet.InputFlagSneaking)
		in.InputData.Set(packet.InputFlagSneakDown)
	}
	if b.walking {
		const v = 0.2159 // steady vanilla walk
		b.eye[0] += v
		in.Position, in.Delta, in.MoveVector = b.eye, mgl32.Vec3{v * 0.546, 0, 0}, mgl32.Vec2{0, 1}
		in.InputData.Set(packet.InputFlagUp)
		in.InputData.Set(packet.InputFlagVerticalCollision)
	}
}
