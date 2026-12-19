package main

import (
	"math"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
)

// A real BDS querytarget reply, as scripts/bds_console.py writes it to bds/console.log.
const queryReply = "[2026-12-18 20:11:10:928 INFO] Target data: [\r\n" +
	"   {\r\n      \"dimension\" : 0,\r\n      \"id\" : -8589934591,\r\n      \"position\" : {\r\n" +
	"         \"x\" : 6.318298339843750,\r\n         \"y\" : 151.6200103759766,\r\n         \"z\" : 0.50\r\n      },\r\n" +
	"      \"uniqueId\" : \"3aa04555-23e2-3f71-ae1f-7c512752a17e\",\r\n      \"yRot\" : -90.0\r\n   }\r\n]\r\n"

func TestParsePositionReadsQuerytarget(t *testing.T) {
	got := parsePosition(queryReply)
	if want := (mgl32.Vec3{6.3183, 151.62, 0.5}); got.Sub(want).Len() > 0.001 {
		t.Fatalf("parsePosition = %v, want %v", got, want)
	}
}

func TestParsePositionWithoutATarget(t *testing.T) {
	for _, out := range []string{"", "[INFO] No targets matched selector\n", `"position" : { "x" : "oops" }`} {
		if got := parsePosition(out); !math.IsNaN(float64(got[0])) {
			t.Fatalf("parsePosition(%q) = %v, want NaN x", out, got)
		}
	}
}

func TestLookFacesTheTarget(t *testing.T) {
	eye := mgl32.Vec3{0.5, 151.62, 0.5}
	for _, c := range []struct {
		name       string
		at         mgl32.Vec3
		yaw, pitch float32
	}{
		{"east (+X)", mgl32.Vec3{10.5, 151.62, 0.5}, -90, 0},
		{"south (+Z)", mgl32.Vec3{0.5, 151.62, 10.5}, 0, 0},
		{"west (-X)", mgl32.Vec3{-9.5, 151.62, 0.5}, 90, 0},
		{"straight down", mgl32.Vec3{0.5, 140, 0.5}, 0, 90},
		{"45 degrees up", mgl32.Vec3{5.5, 156.62, 0.5}, -90, -45},
	} {
		yaw, pitch := look(eye, c.at)
		if math.Abs(float64(yaw-c.yaw)) > 0.01 || math.Abs(float64(pitch-c.pitch)) > 0.01 {
			t.Errorf("%s: look = (%.2f, %.2f), want (%.2f, %.2f)", c.name, yaw, pitch, c.yaw, c.pitch)
		}
	}
}

func TestBlockActsOnePerBlock(t *testing.T) {
	ps := []protocol.BlockPos{{2, 150, 0}, {2, 151, 0}}
	got := blockActs(protocol.PlayerActionCrackBreak, 4, ps...)
	if len(got) != 2 {
		t.Fatalf("got %d actions, want 2", len(got))
	}
	for i, a := range got {
		if a.Action != protocol.PlayerActionCrackBreak || a.BlockPos != ps[i] || a.Face != 4 {
			t.Errorf("action %d = %+v", i, a)
		}
	}
	if len(blockActs(protocol.PlayerActionStartBreak, 4)) != 0 {
		t.Fatal("no blocks should give no actions")
	}
}
