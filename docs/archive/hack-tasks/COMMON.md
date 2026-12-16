# Hack modules: shared rules for every worker

Repo: D:\Documents\Projects\minecraft (Go 1.27 module `mcproxy`). It is a man-in-the-middle proxy for
Minecraft Bedrock 1.26.66 (protocol 2225) built on gophertunnel. The player's Android client (MuMu
emulator) connects to the proxy; the proxy connects to the player's own Realm. We are building a
Wurst-style cheat client as proxy-side modules in package `internal/hack`.

## Read first (do not edit these shared files)
- internal/hack/module.go: Module interface, Base, settings (Bool/Float/Int/Enum), Ctx.
- internal/hack/world.go: World tracker (Self, Entities, Inventory, Offhand, ItemNames, Nearby, LookAt, LookVector, DistanceToBox).
- internal/hack/manager.go: how hooks/ticks are called (20 Hz OnTick, OnClientPacket, OnServerPacket), Register().
- internal/hack/mod_autosprint.go: the reference module. Copy its shape.
- internal/hack/helpers_test.go: fakeCtx, testWorld(), item(), authInput(), spawnMob(), spawnPlayer(), sentTo[T]().
- gophertunnel source (the fork actually used): C:\Users\me\go\pkg\mod\github.com\!hashim!the!arab\gophertunnel@v1.25.3-0.20261120221519-0329753ba2b2\minecraft\protocol (packet\ subdir for packets). Check real field and constant names there; do not guess.
- internal/xray/outline.go shows working PrimitiveShapes (BoxShape/TextShape) usage that renders on this client.

## Rules
- Each module is its own file `internal/hack/mod_<id>.go` registering itself with `func init() { Register(func() Module { return NewX() }) }`, plus `mod_<id>_test.go`.
- ONLY create/edit the files listed in your task. Never edit module.go, world.go, manager.go, helpers_test.go, or anything outside internal/hack. If you need a helper, put it in one of your own files. Other workers write other modules in the same package at the same time, so prefix private helpers and types with your module id (e.g. `killauraPick`) to avoid name clashes.
- Hooks run under the manager lock: never block, never sleep, never call Manager methods. Inject packets with ctx.SendToServer / ctx.SendToClient.
- Packets passed to hooks may be modified in place and returned.
- OnDisable must undo client-side effects (clear shapes, restore values).
- Tests: real behavioral tests through the module's hooks with fakeCtx and testWorld (happy path, edge cases, disabled/out-of-range cases). Never use t.Skip, .only, or read source files in tests. Never weaken a test to make it pass.
- Done means `go vet ./internal/hack/` and `go test ./internal/hack/` both pass (the whole package; if another worker's in-progress file breaks compilation, wait a minute and retry, do not edit it), and `gofmt -l internal/hack` lists none of your files. Do at least two check-fix passes.
- Finish with a short report: files written, what each module sends on the wire, known limits. End with the marker line given in your task.
