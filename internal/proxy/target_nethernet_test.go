package proxy

import (
	"context"
	"testing"

	"github.com/sandertv/gophertunnel/minecraft"
)

func TestNetherNetTargetDialsHTTPSignaling(t *testing.T) {
	tg := NetherNetTarget(" 127.0.0.1:19132 ", nil)
	if tg.ID != "server:127.0.0.1:19132" || tg.IsRealm {
		t.Fatalf("target = %+v", tg)
	}
	network, addr, err := tg.Resolve(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := network.(minecraft.NetherNet); !ok || addr != "http://127.0.0.1:19132" {
		t.Fatalf("resolve = %T %q", network, addr)
	}
}
