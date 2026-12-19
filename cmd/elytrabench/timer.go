package main

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// runTimer checks whether the server simulates every PlayerAuthInput it receives (a "timer"):
// each run glides for the same wall-clock time while sending rate inputs per 50 ms, optionally
// with one rocket, and reports how far the server really moved the player. Distance growing with
// the rate means extra inputs buy extra movement; equal distances mean the server paces them.
// idle seconds without any input before each run show whether skipped inputs can be banked.
func runTimer(conn *minecraft.Conn, st *state, rid uint64, name, logPath string, rates []int, rocket bool, secs, idle float64) {
	tick := uint64(9000)
	for _, rate := range rates {
		console(fmt.Sprintf("replaceitem entity %q slot.hotbar 0 firework_rocket 64", name),
			fmt.Sprintf("tp %q 0.5 200 0.5", name))
		time.Sleep(1500*time.Millisecond + time.Duration(idle*float64(time.Second)))
		st.mu.Lock()
		start := mgl32.Vec3{0.5, 201.62, 0.5}
		if st.teleport != nil {
			start = *st.teleport
		}
		item := st.hotbar0
		st.corrections = 0
		st.mu.Unlock()
		_ = conn.WritePacket(&packet.MobEquipment{EntityRuntimeID: rid, NewItem: item, WindowID: protocol.WindowIDInventory})

		pos, seen, sent := start, 0, 0
		frames := int(secs * 20)
		began := time.Now()
		for f := 0; f < frames; f++ {
			for r := 0; r < rate; r++ {
				tick++
				st.mu.Lock()
				if st.corrections != seen && st.lastCorr != nil {
					seen = st.corrections
					pos = st.lastCorr.Position
				}
				glidingNow := st.gliding
				item = st.hotbar0
				st.mu.Unlock()
				in := &packet.PlayerAuthInput{
					Pitch: 10, Yaw: -90, HeadYaw: -90, InteractPitch: 10,
					Position: pos, InputMode: packet.InputModeMouse, PlayMode: packet.PlayModeNormal,
					InteractionModel: packet.InteractionModelCrosshair, Tick: tick,
					InputData: protocol.NewInputFlags(packet.InputFlagCount),
				}
				if f == 3 && r == 0 && !glidingNow {
					in.InputData.Set(packet.InputFlagStartJumping)
					in.InputData.Set(packet.InputFlagJumping)
					in.InputData.Set(packet.InputFlagStartGliding)
				}
				if rocket && f >= 3 {
					in.Pitch, in.InteractPitch = 0, 0
				}
				if rocket && f == 6 && r == 0 && item.Stack.Count > 0 {
					in.InputData.Set(packet.InputFlagPerformItemInteraction)
					in.ItemInteractionData = protocol.Option(protocol.UseItemTransactionData{
						ActionType: protocol.UseItemActionClickAir, TriggerType: protocol.TriggerTypePlayerInput,
						Hand: protocol.HandSlotMainHand, HeldItem: item, Position: pos, BlockFace: -1,
						ClientPrediction: protocol.ClientPredictionSuccess,
					})
				}
				_ = conn.WritePacket(in)
				sent++
			}
			time.Sleep(time.Until(began.Add(time.Duration(f+1) * 50 * time.Millisecond)))
		}
		time.Sleep(300 * time.Millisecond)
		real := queryPos(name, logPath)
		st.mu.Lock()
		corr := st.corrections
		st.mu.Unlock()
		feet := start.Sub(mgl32.Vec3{0, 1.62, 0})
		d := real.Sub(feet)
		fmt.Printf("rate %dx (%d inputs in %.1f s, rocket %v): moved x %+.1f  y %+.1f  z %+.1f  corrections %d\n",
			rate, sent, secs, rocket, d[0], d[1], d[2], corr)
	}
}

// timerRates turns "1,2,3" into input-per-tick rates, skipping anything that is not 1..10.
func timerRates(spec string) []int {
	var out []int
	for _, s := range strings.Split(spec, ",") {
		if n, err := strconv.Atoi(strings.TrimSpace(s)); err == nil && n >= 1 && n <= 10 {
			out = append(out, n)
		}
	}
	return out
}
