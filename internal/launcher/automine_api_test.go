package launcher

import (
	"net/http"
	"testing"

	"mcproxy/internal/hack"
	"mcproxy/internal/proxy"
)

type autoMineRuntime struct {
	fixtureRuntime
	offline bool
	up      int32
}

func (a *autoMineRuntime) AutoMine(up int32) (hack.AutoMineView, error) {
	a.up = up
	if a.offline {
		return hack.AutoMineView{}, proxy.ErrNotInGame
	}
	return hack.AutoMineView{Marks: []hack.AutoMineMark{{X: 1, Y: 2, Z: 3, Block: "stone"}},
		Layer: hack.AutoMineLayer{Size: 1, Names: []string{"minecraft:grass_block", "minecraft:water"}, Cells: []int{1}}}, nil
}

type autoMineReply struct {
	InGame bool `json:"in_game"`
	Reason string
	View   hack.AutoMineView
	Colors []string
}

func TestAutoMineAPIReturnsTheViewWithOneColorPerLayerName(t *testing.T) {
	rt := &autoMineRuntime{fixtureRuntime: fixtureRuntime{sessions: 1}}
	h, err := New("127.0.0.1:8787", 19135, NoRealms{}, &fixtureDevice{}, rt, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	var got autoMineReply
	if code := getJSON(t, h, "/api/automine?up=-3", &got); code != http.StatusOK || rt.up != -3 {
		t.Fatalf("code %d, up %d", code, rt.up)
	}
	if !got.InGame || len(got.View.Marks) != 1 || len(got.Colors) != 2 || len(got.Colors[0]) != 7 || got.Colors[0] == got.Colors[1] {
		t.Fatalf("reply = %+v", got)
	}
	for _, bad := range []string{"x", "1.5", "999", "-999"} {
		if code := getJSON(t, h, "/api/automine?up="+bad, nil); code != http.StatusBadRequest {
			t.Errorf("up=%s gave %d, want 400", bad, code)
		}
	}
	rt.offline = true
	got = autoMineReply{}
	if getJSON(t, h, "/api/automine", &got); got.InGame || got.Reason == "" {
		t.Fatalf("offline reply = %+v", got)
	}
}

func TestAutoMineAPINeedsTheRunningProxy(t *testing.T) {
	h, err := New("127.0.0.1:8787", 19135, NoRealms{}, &fixtureDevice{}, &fixtureRuntime{}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if code := getJSON(t, h, "/api/automine", nil); code != http.StatusServiceUnavailable {
		t.Fatalf("code %d, want 503", code)
	}
}
