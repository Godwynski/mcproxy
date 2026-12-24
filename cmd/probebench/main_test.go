package main

import (
	"math"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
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

func TestScatterKeepsTheLaneClearAndCellsDifferent(t *testing.T) {
	cells := scatter(7, 220)
	seen := map[protocol.BlockPos]bool{}
	for _, p := range cells {
		if seen[p] {
			t.Fatalf("%v twice", p)
		}
		seen[p] = true
		if p[1] < 152 && p[2] >= -1 && p[2] <= 1 {
			t.Fatalf("%v blocks the way", p)
		}
		if side := math.Hypot(float64(p[1])+0.5-151.62, float64(p[2])); side > 4.25 {
			t.Fatalf("%v is never in reach from the lane (%.2f)", p, side)
		}
	}
	if len(cells) != 220 || scatter(7, 1)[0] != cells[0] || scatter(8, 1)[0] == cells[0] {
		t.Fatal("a seed should always give the same cells, another seed others")
	}
}

func TestFoundBlocksReadsOnlyConfirmedPositions(t *testing.T) {
	got := foundBlocks("[INFO] Successfully found the block at 3, 150, -4.\n[INFO] The block at 5, 150, 2 is Stone (expected: Air).\nSuccessfully found the block at -1,151,0.")
	if len(got) != 2 || !got[protocol.BlockPos{3, 150, -4}] {
		t.Fatalf("%v", got)
	}
}

func TestSubChunkRequestCoversTheChunk(t *testing.T) {
	rq := subChunkRequest(&packet.LevelChunk{Position: protocol.ChunkPos{2, -1}}, 14)
	if rq.Position != (protocol.SubChunkPos{2, -4, -1}) || len(rq.Offsets) != 14 || rq.Offsets[13] != (protocol.SubChunkOffset{0, 13, 0}) {
		t.Fatalf("%+v", rq)
	}
	if n := len(subChunkRequest(&packet.LevelChunk{}, -1).Offsets); n != 24 {
		t.Fatalf("no limit asks for %d, want all 24", n)
	}
}
