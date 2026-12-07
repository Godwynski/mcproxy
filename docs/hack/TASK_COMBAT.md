# Task: Combat modules (read docs/hack/COMMON.md first)

Write these files (each with a _test.go) in internal/hack:

1. **mod_killaura.go**: id "killaura", CatCombat. Settings: range Float(def 3.6, 1..6, step 0.1), cps Int(def 10, 1..20), targets Enum(def "all"; options "all", "players", "mobs", "hostile"), multi Bool(false; true = hit up to 3 targets per swing), swing Bool(true).
   - On tick: respect cps with a tick accumulator (20 ticks/s).
   - Pick targets with w.Nearby(range, filter): living only (Entity.IsLiving), skip dead (Health known and <= 0), skip friends.
   - Attack by sending to the server `packet.InventoryTransaction{TransactionData: &protocol.UseItemOnEntityTransactionData{TargetEntityRuntimeID, ActionType: protocol.UseItemOnEntityActionAttack, HotBarSlot: int32(w.Self.HeldSlot), HeldItem: w.HeldItem(), Position: w.Self.Pos}}` and, if swing, `packet.Animate{ActionType: packet.AnimateActionSwingArm, EntityRuntimeID: w.Self.RuntimeID}` (check exact names and field types in the fork).
   - Do NOT rewrite the player's yaw/pitch (the server uses it for movement).
   - Do nothing while w.Self.Dead or before any PlayerAuthInput was seen (w.Self.Tick == 0).
   - Put shared helpers here: `var Friends = map[string]bool{}` (lowercase names), `func IsFriend(name string) bool`, and `func attackEntity(ctx Ctx, w *World, e *Entity, swing bool) error`.
2. **mod_triggerbot.go**: id "triggerbot", CatCombat. Attacks the living entity under the crosshair: ray from w.Self.Pos along LookVector(w.Self.Yaw, w.Self.Pitch), slab-intersect each candidate's hitbox (0.6 wide, 1.8 tall; players' Pos is eye height so feet = Pos.Y-1.62) within range Float(def 3.5, 1..6). cps Int(def 8, 1..20). Uses attackEntity. Respects IsFriend.
4. **mod_velocity.go**: id "velocity", name "Velocity", CatCombat. Server->client `packet.SetActorMotion` whose EntityRuntimeID == w.Self.RuntimeID: settings horizontal Float(0, 0..100) percent and vertical Float(0, 0..100) percent. Both 0 = drop the packet; otherwise scale the components and forward. Description says it is experimental on server-authoritative movement servers.
5. **mod_autototem.go**: id "autototem", CatCombat. When w.Offhand is empty (Count==0 or NetworkID==0) and an inventory slot holds "minecraft:totem_of_undying", move it to the offhand:
   - Send the server a `packet.ItemStackRequest` with one request (unique negative RequestID: start at -1001, subtract 2 each time) containing the correct move action (read the fork's protocol/item_stack_request.go; Place or Take). Source: hotbar slots 0-8 use protocol.ContainerHotBar, slots 9-35 use protocol.ContainerInventory, StackNetworkID from the ItemInstance. Destination: protocol.ContainerOffhand slot 1 (verify the offhand slot number used by stack requests in the fork or gophertunnel docs/comments; if unsure use 1). Count = stack count.
   - Keep the real client consistent: send the client InventorySlot packets for the emptied source slot (WindowID 0) and the offhand (WindowID 119, slot 0), and update w.Inventory/w.Offhand.
   - Drop server->client `packet.ItemStackResponse` entries whose RequestID is ours (drop the whole packet if only ours remain).
   - At most one attempt per 10 ticks; never while dead.

Done marker: end your report with a line exactly `COMBAT TASK COMPLETE`.
