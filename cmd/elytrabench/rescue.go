package main

import (
	"fmt"
	"time"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// runRescue replays hack.VoidRescue's inputs against BDS: fall, open the elytra with the
// StartGliding flag, look up (pitch -80) and use firework rockets, then reports where the server
// really put the player. A glide-only control run shows what happens without rockets.
func runRescue(conn *minecraft.Conn, st *state, rid uint64, name, logPath, use string, pitch float32, face int32, runs []bool) {
	console(fmt.Sprintf("gamemode survival %q", name),
		fmt.Sprintf("replaceitem entity %q slot.armor.chest 0 elytra", name),
		fmt.Sprintf("effect %q resistance 9999 255 true", name))
	tick := uint64(5000)
	for _, rockets := range runs {
		console(fmt.Sprintf("replaceitem entity %q slot.hotbar 0 firework_rocket 64", name),
			fmt.Sprintf("tp %q 0.5 200 0.5", name))
		time.Sleep(1500 * time.Millisecond)
		st.mu.Lock()
		start := mgl32.Vec3{0.5, 201.62, 0.5}
		if st.teleport != nil {
			start = *st.teleport
		}
		item := st.hotbar0
		st.corrections = 0
		fmt.Printf("run start: server says gliding=%v\n", st.gliding)
		st.glideFlips = nil
		st.mu.Unlock()
		_ = conn.WritePacket(&packet.MobEquipment{EntityRuntimeID: rid, NewItem: item, WindowID: protocol.WindowIDInventory})

		pos, seen, used := start, 0, 0
		for i := 0; i < 120; i++ {
			tick++
			st.mu.Lock()
			if st.corrections != seen && st.lastCorr != nil {
				seen = st.corrections
				pos = st.lastCorr.Position // the server's truth (eye height)
			}
			item = st.hotbar0
			st.mu.Unlock()
			in := &packet.PlayerAuthInput{
				Pitch: 10, Yaw: -90, HeadYaw: -90, InteractPitch: 10,
				Position: pos, InputMode: packet.InputModeMouse, PlayMode: packet.PlayModeNormal,
				InteractionModel: packet.InteractionModelCrosshair, Tick: tick,
				InputData: protocol.NewInputFlags(packet.InputFlagCount),
			}
			st.mu.Lock()
			glidingNow := st.gliding
			st.mu.Unlock()
			if i == 3 && !glidingNow { // VoidRescue's deploy input, only when not already gliding
				in.InputData.Set(packet.InputFlagStartJumping)
				in.InputData.Set(packet.InputFlagJumping)
				in.InputData.Set(packet.InputFlagStartGliding)
			}
			if i >= 3 && rockets {
				in.Pitch, in.InteractPitch = pitch, pitch
			}
			var tx packet.Packet
			if rockets && i >= 6 && (i-6)%20 == 0 && item.Stack.Count > 0 {
				data := protocol.UseItemTransactionData{
					ActionType: protocol.UseItemActionClickAir, TriggerType: protocol.TriggerTypePlayerInput,
					HotBarSlot: 0, Hand: protocol.HandSlotMainHand, HeldItem: item, Position: pos, BlockFace: face,
					ClientPrediction: protocol.ClientPredictionSuccess,
				}
				if use == "tx" {
					tx = &packet.InventoryTransaction{TransactionData: &data}
				} else {
					in.InputData.Set(packet.InputFlagPerformItemInteraction)
					in.ItemInteractionData = protocol.Option(data)
				}
				used++
			}
			_ = conn.WritePacket(in)
			if tx != nil {
				_ = conn.WritePacket(tx)
			}
			if i%10 == 9 {
				fmt.Printf("   t%-3d server eye y %.1f\n", i, pos[1])
			}
			time.Sleep(50 * time.Millisecond)
		}
		time.Sleep(300 * time.Millisecond)
		real := queryPos(name, logPath)
		label := "glide only (control)"
		if rockets {
			label = fmt.Sprintf("glide + %d rockets (%s), pitch %.0f", used, use, pitch)
		}
		st.mu.Lock()
		left := st.hotbar0.Stack.Count
		fmt.Printf("glide flag changes (tick numbers are the server's): %v\n", st.glideFlips)
		st.mu.Unlock()
		if rockets {
			fmt.Printf("rockets left in slot 0: %d of 64\n", left)
		}
		fmt.Printf("%-32s start feet y %.1f  end feet y %.1f  change %+.1f\n", label, start[1]-1.62, real[1], real[1]-(start[1]-1.62))
	}
}
