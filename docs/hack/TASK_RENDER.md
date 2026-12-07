# Task: Render modules + framework tests (read docs/hack/COMMON.md first)

Write these files (each with a _test.go) in internal/hack. Rendering uses `packet.PrimitiveShapes` (debug shapes, which this 1.26 client renders). Study internal/xray/outline.go for exactly how boxes and text are built, what `Location` means (box centre vs corner), how shapes are removed, and NetworkID namespaces. Your NetworkID namespaces: ESP 0x4553<<48, tracers 0x5452<<48, nametags 0x4E54<<48, each OR'd with the entity runtime ID's low 48 bits.

1. **mod_esp.go**: id "esp", CatRender. Box around each tracked entity within range Float(def 64, 8..128). Settings: players Bool(true), mobs Bool(true), hostileonly Bool(false), items Bool(false). Colours: players red, hostile orange, passive green, items yellow.
   - Every 2 ticks: send boxes for entities in range that are new or moved > 0.05; send removal shapes for entities that left range or were removed. Cap 200 shapes, at most 128 shapes per packet.
   - Box 0.6x1.8x0.6 (items 0.4 cube), centred on the hitbox (players' Pos is eye height: feet = Pos.Y-1.62). DimensionID = w.Self.Dimension.
   - OnDisable removes every shape drawn. On a server ChangeDimension packet, forget drawn shapes (the client clears them).
2. **mod_tracers.go**: id "tracers", CatRender. LineShape from a point 0.5 blocks in front of the eyes (LookVector) to each target's hitbox centre. Same range/colours/cadence/removal as ESP; settings players Bool(true), mobs Bool(false), hostileonly Bool(true). Re-send when either end moved > 0.1.
3. **mod_nametags.go**: id "nametags", CatRender. TextShape label 0.5 above each player's head (mobs too if `mobs` Bool(false) is on) within range Float(64): "<name> §c<health>❤§r §7<dist>m" (omit health if unknown; mobs use type without "minecraft:" when no name). Depth test off so it shows through walls (see outline.go). Update every 5 ticks only when text or position changed.
4. **mod_fullbright.go**: id "fullbright", CatRender. Sends the client a packet.MobEffect add of night vision (effect 16, amplifier 0, very long duration, particles off) for w.Self.RuntimeID on enable and a remove on disable; re-sends after a server Respawn or ChangeDimension packet. Check packet.MobEffect fields and constants in the fork.
5. **manager_test.go**: behavioral tests of the framework using AutoSprint and a small test-only module defined in the test file:
   - All() returns modules sorted by category order then name.
   - HandleClient/HandleServer only call enabled modules, and honour drop and replace.
   - Command: ".t autosprint", ".autosprint", ".set autosprint nope 1" (error message for unknown setting), ".info autosprint", unknown command returns handled=false.
   - Settings: Float/Int clamp out-of-range, Enum case-insensitive, Bool rejects garbage.
   - Persistence round-trip with t.TempDir(): enable + set a value, Stop, new Manager with same path, Start → enabled with saved value.
   - Panic disables all; a module whose hook panics is reported via Say and does not crash.
   - OpenGUI sends a ModalFormRequest with FormID >= FormIDBase; HandleForm with response "0" opens the first category; a custom form response toggles the module and applies a slider value.
   - AutoSprint: forward input gets StartSprinting+Sprinting; sneaking input does not.

Done marker: end your report with a line exactly `RENDER TASK COMPLETE`.
