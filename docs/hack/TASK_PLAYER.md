# Task: Player / Movement / Other modules (read docs/hack/COMMON.md first)

Write these files (each with a _test.go) in internal/hack:

1. **mod_autorespawn.go**: id "autorespawn", CatPlayer. When the server sends `packet.Respawn` with State == packet.RespawnStateSearchingForSpawn for us, or w.Self.Dead becomes true, wait delay Int(def 10 ticks, 0..100) then send the server `packet.Respawn{State: packet.RespawnStateClientReadyToSpawn, EntityRuntimeID: w.Self.RuntimeID}` and `packet.PlayerAction{EntityRuntimeID: self, ActionType: protocol.PlayerActionRespawn}`, once per death. Verify names in the fork.
2. **mod_autoeat.go**: id "autoeat", CatPlayer. When w.Self.Hunger <= threshold Int(def 14, 1..19) and a hotbar slot (0-8) holds food (list in your file: cooked meats/fish, bread, baked_potato, golden_carrot, carrot, apple, golden_apple, enchanted_golden_apple, melon_slice, sweet_berries, cookie, pumpkin_pie, beetroot, potato, stews/soups, dried_kelp), eat it with a state machine in OnTick:
   - switch held slot by sending MobEquipment to the server AND the client;
   - use the item for ~32 ticks (read the fork: in 1.26 using an item is sent via PlayerAuthInput ItemInteractionData + InputFlagPerformItemInteraction and/or InventoryTransaction UseItemTransactionData ActionType UseItemActionClickAir; pick what the real client sends, document the choice in a comment);
   - release with ReleaseItemTransactionData ActionType ReleaseItemActionConsume;
   - switch back to the original slot. Skip while dead.
3. **mod_antiafk.go**: id "antiafk", CatPlayer. Every interval Int(def 30 s, 5..300) set InputFlagStartJumping, InputFlagJumping and InputFlagJumpDown on one PlayerAuthInput. Avoids idle kicks.
4. **mod_fly.go**: id "fly", name "Fly", CatMovement. Track the last server `packet.UpdateAbilities` for our unique ID. On enable send the client a copy with the base layer's AbilityMayFly and AbilityFlying bits set (values + mask, read protocol/abilities.go) and FlySpeed = speed Float(def 0.05, 0.01..0.5). While enabled, rewrite later server UpdateAbilities for us the same way. On disable resend the last server abilities unchanged. If none was seen yet, build one from w.Self (UniqueID, layer base with default walk/fly speeds). Description: Realms with server-authoritative movement may rubber-band you.
5. **mod_nofall.go**: id "nofall", CatPlayer. Track fall distance from PlayerAuthInput Y deltas (reset when Y stops decreasing). When fall distance passes 3 blocks, send the server PlayerAction StartGlide then StopGlide once per fall (verify constant names; if PlayerAction gliding was replaced by input flags in 1.26, set InputFlagStartGliding then InputFlagStopGliding on consecutive inputs instead). Description: experimental, may not work on server-authoritative movement.
6. **mod_radar.go**: id "radar", CatOther. Every interval Int(def 5 s, 1..60) prints via ctx.Say the 8 closest players and hostile mobs within 64 blocks with distance and 8-way compass direction (N/NE/E/... from the player's position, Minecraft axes: -Z north, +X east), only when the list text changed.

Done marker: end your report with a line exactly `PLAYER TASK COMPLETE`.
