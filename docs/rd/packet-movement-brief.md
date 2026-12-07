# Brainstorm brief: packet-driven movement for the diamond miner (read-only design task)

You are advising on a Go MITM proxy for Minecraft Bedrock 1.26.66 (gophertunnel). The proxy sits between a
phone/emulator client (MuMu, Android) and a server (Bedrock Realm in production; local BDS 1.26.66.1 for tests).
The server uses **server-authoritative movement** (client sends PlayerAuthInput every tick with Position, Delta,
MoveVector, Yaw/Pitch/HeadYaw, InputData flags, Tick, BlockActions; server simulates and sends
CorrectPlayerMovePrediction when it disagrees).

Repo: D:\Documents\Projects\minecraft. Relevant code (read what you need, do not edit):
- internal/hack/mod_diamondminer.go (+ _keys.go, _yaw.go, _probe.go, _tools.go): autonomous miner. It plans a
  dig-aware A* path (internal/miner) and walks it step by step (Flat/Up/Down steps, 1x2 tunnels).
- internal/hack/mod_freecam.go: example of rewriting every outgoing PlayerAuthInput (freezes server position).
- internal/hack/world.go, world_actions.go: World model (Self.Pos is eye pos from PAI, chunk cache, block
  breaking via BlockActions injected into PAI - breaking works without looking at the block).
- internal/launcher/mumu.go, mumu_keys.go: current movement = holding W/A/S/D on the emulator keyboard via adb
  sendevent (camera parked on a cardinal; keys chosen per world direction).
- docs/rd/diamond-miner-live-2026-11-26.md: live findings.

Facts learned live (local BDS, keep these in mind):
1. The client ignores MovePlayer(MoveModeRotation) for itself. MovePlayer(MoveModeReset) to the client does
   move/turn it, but eases in over a few ticks with variable gain 0.5-1.0, a newer packet restarts the ease, and
   each Reset rubber-bands the player to the packet position.
2. While the touch joystick is held, a Reset turn applies only ~10%.
3. Keyboard WASD through adb works: ~3 blocks per 0.6 s, moves relative to the camera. adb key latency ~0.1-0.3 s
   (release lag makes it overshoot step-downs).
4. Pickups send no InventorySlot; TakeItemActor is used.
5. Server accepted block breaks from BlockActions without facing the block.

Problem the user raised: input via emulator keys/touch is laggy and fragile. If the user touches the mouse or
screen, the camera turns and WASD now points the wrong way, so the bot walks off. The user asks: instead of
pressing buttons, have the proxy send packets "just enough" to move the player on the Realm so it is accurate and
cannot be disturbed by the user moving the mouse.

Candidate designs (critique them, add better ones):
A. Input injection: rewrite outgoing PAI MoveVector/InputData(Up,...)/Yaw only; server simulates the move; client
   never moved, so the server corrects the client every tick.
B. Proxy-owned position ("puppet"): while the miner walks, the proxy computes the player's position itself each
   tick with a Bedrock-accurate walk physics + collision against its chunk cache, and writes a consistent PAI
   (Position, Delta, MoveVector=(0,1) toward the path, Yaw=path heading, InputData Up/Jumping/
   VerticalCollision, etc.) to the server, ignoring the client's own movement fields. The client display is kept
   in sync by sending it MovePlayer(Reset/Teleport/Normal?) or CorrectPlayerMovePrediction with the client's own
   current yaw/pitch so the user's camera is untouched.
C. Keep emulator keys, but pick keys every tick relative to the camera yaw read from the client's PAI (so mouse
   moves are compensated), 8 directions plus centring.
D. SetActorMotion (velocity pushes) to the client each tick so the client's own physics moves it honestly.

Questions to answer concretely:
1. Which design (or hybrid) is best for a Realm (BDS with server-auth movement, possible anti-cheat corrections)?
   Rank them with reasons: accuracy, risk of corrections/kicks, robustness to user input, implementation cost.
2. For your top pick: exact per-tick algorithm, which PAI fields must be set and to what (include the Bedrock
   ground walk physics constants: walk speed attribute 0.1, friction/slipperiness, acceleration formula,
   step-up / jump velocity 0.42, gravity 0.08 and drag 0.98, how BDS validates), how to keep the client view
   synced, how to hand control back to the user cleanly, how to detect and recover from
   CorrectPlayerMovePrediction.
3. Failure modes and a live test plan on local BDS (what to log, what proves it works).
4. Anything in the current code that would conflict.

Output: a concise design memo (<= 900 words). No code edits.
