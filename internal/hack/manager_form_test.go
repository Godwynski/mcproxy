package hack

import (
	"encoding/json"
	"slices"
	"testing"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
)

// The in-game menu sends every setting back, changed or not.
func TestModuleMenuChoosesAFillerLikeThePageDoes(t *testing.T) {
	at := NewAutoTunnel()
	m := NewManager(&fakeCtx{}, placerTestWorld(protocol.BlockPos{0, 64, 0}, nil), "", []Module{at})
	submit := func(filler string) {
		t.Helper()
		answer := []any{nil, false}
		for _, s := range at.Settings() {
			switch v := s.(type) {
			case *EnumSetting:
				choice := v.Value
				if v == at.blockSource {
					choice = filler
				}
				answer = append(answer, slices.Index(v.Options, choice))
			case *BoolSetting:
				answer = append(answer, v.Value)
			case *IntSetting:
				answer = append(answer, v.Value)
			case *FloatSetting:
				answer = append(answer, v.Value)
			default:
				answer = append(answer, s.String())
			}
		}
		raw, err := json.Marshal(answer)
		if err != nil {
			t.Fatal(err)
		}
		if err := m.applyModuleForm(at, raw); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := m.Command(".autotunnel block cobbled_deepslate"); err != nil || at.customBlock == "" {
		t.Fatalf("setup: custom=%q err=%v", at.customBlock, err)
	}
	custom := at.customBlock
	submit(at.blockSource.Value)
	if at.customBlock != custom {
		t.Errorf("sending the menu without a change replaced the filler %s with %q", custom, at.customBlock)
	}
	submit("blackstone")
	if at.blockSource.Value != "blackstone" || at.customBlock != "" {
		t.Errorf("chose blackstone: source=%q, but the tunnel fills with %q", at.blockSource.Value, at.customBlock)
	}
}
