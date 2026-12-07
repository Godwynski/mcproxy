# Task: shared server-side inventory screen for item stack requests (write access)

Repo D:\Documents\Projects\minecraft (Go, gophertunnel fork, Bedrock 1.26.66 MITM proxy). Package `internal/hack`.

## Problem (verified live on BDS 1.26.66, 2026-11-26)
BDS rejects an ItemStackRequest whose source/destination is a main-inventory slot (container 29
`protocol.ContainerInventory`, slots 9-35) with status 49 (`FailedToValidateSrcSlot`) unless the player's inventory
screen is open on the server. Live, AutoTotem moving a totem from inventory slot 14 to the offhand silently fails.
What the real client does, and what works (already implemented privately in
`internal/hack/mod_diamondminer_supplies.go`: `sendStackRequest`, `sendStackNow`, `supplyResponse`, `closeInvIfDone`,
`minerInvScreen`; read it, it is the reference):
1. client -> server `packet.Interact{ActionType: packet.InteractActionOpenInventory, TargetEntityRuntimeID: self}`
2. server -> client `packet.ContainerOpen{WindowID: N (2, 3, 4... increments), ContainerType: 0xff}`
3. requests are now accepted (slots are absolute: hotbar container 28 = 0-8, inventory 29 = 9-35, offhand 33 slot 1)
4. close: client -> server `packet.ContainerClose{WindowID: N, ContainerType: 0xf7}`; BDS echoes the same packet back.
When the proxy opens the screen by itself, ContainerOpen and the echoed ContainerClose must NOT reach the client (no UI
pops up). When the user has opened their own inventory (client sent Interact OpenInventory and got ContainerOpen type
0xff not caused by us, until a ContainerClose for that window), requests can go out directly and we must not close it.

## Do
1. New file `internal/hack/invscreen.go`: a shared helper owned by `World` (add one field to `World` in world.go and
   nothing else there), e.g. `w.Inv`:
   - `Send(ctx Ctx, req protocol.ItemStackRequest)`: if the screen is open (ours or the user's) send now; otherwise
     queue, send Interact OpenInventory once, wait for ContainerOpen (timeout 40 ticks -> drop the queue and report
     failure to the caller via a callback or a returned channel/ID set; keep it simple and testable).
   - track request IDs it sent; when all responses for our open screen have arrived and the queue is empty, close it.
   - `ObserveServer(ctx, pk) (drop bool)` and `ObserveClient(pk)` hooks: swallow ContainerOpen/echoed ContainerClose
     that we caused; track the user's own open/close. Never drop ItemStackResponse (modules filter their own).
   - `Tick()` for timeouts. Call the hooks from `Manager` (`manager.go`: HandleServer/HandleClient/tick) BEFORE modules
     run, so a dropped packet never reaches modules or the client.
2. Migrate `mod_autototem.go`, `mod_autoarmor.go`, `mod_replenish.go` to send through it (keep their own pending-ID
   response filtering and optimistic updates; on a reported open failure, undo their optimistic update the way they
   would for a rejected response).
3. Do NOT edit `mod_diamondminer*.go`, `puppet.go`, `internal/miner/**` (someone else is editing them now). Leave a
   short note at the end of your report on how the miner should switch to the shared helper.

## Tests (mandatory, real behaviour, no source-regex tests, no skips, don't mock the unit under test)
In `internal/hack/invscreen_test.go` + update module tests: open->request->close order; ContainerOpen/Close answers
are dropped (via `Manager.HandleServer`) when ours and passed through when the user's; requests while the user's screen
is open go out immediately with no Interact/close; open timeout fails queued requests; two modules sending at once
share one open/close; AutoTotem end-to-end with a fake server answering (see `minerTestEnv.serve` in
`mod_diamondminer_supplies_test.go` for a pattern). Existing tests must keep passing.

## Verify
`go build ./... && go vet ./... && go test -count=1 ./internal/hack/ ./internal/proxy/` and `gofmt -l internal`.
At least 2 check-fix passes. End your report with `TASK COMPLETE`.
