import test from "node:test";
import assert from "node:assert/strict";
import { AbilityRegistry } from "../dist/pack/scripts/policy.js";
import { KillAuraEngine } from "../dist/pack/scripts/killaura.js";
import {
  MENU_ID,
  RESET_ID,
  handleResetRequest,
  handleScriptEvent,
  openSurvivalMenu,
} from "../dist/pack/scripts/menu.js";
import { createFakeFormFactory, createFakePlayer } from "./helpers.mjs";

test("example:menu shows toggles and Reset Abilities for authorized Survival player", async () => {
  const registry = new AbilityRegistry();
  const aura = new KillAuraEngine(registry);
  const forms = createFakeFormFactory({ canceled: false, selection: 0 });
  const op = createFakePlayer({ id: "op-menu", playerPermissionLevel: 2, gameMode: "Survival" });

  // Button 0: toggle NoFall ON
  await openSurvivalMenu(op, registry, aura, forms.createForm);
  assert.equal(forms.shownForms.length, 1);
  assert.equal(forms.shownForms[0].buttons.length, 5);
  assert.match(forms.shownForms[0].buttons[0], /NoFall/i);
  assert.match(forms.shownForms[0].buttons[1], /Hostile Aura/i);
  assert.match(forms.shownForms[0].buttons[2], /Glide/i);
  assert.match(forms.shownForms[0].buttons[3], /Rocketless Elytra Boost.*OFF/i);
  assert.match(forms.shownForms[0].buttons[4], /Reset Abilities/i);
  assert.equal(registry.getState(op.id).noFall, true);

  // Button 1: toggle Hostile Aura ON
  forms.setNextResponse({ canceled: false, selection: 1 });
  await openSurvivalMenu(op, registry, aura, forms.createForm);
  assert.equal(registry.getState(op.id).killAura, true);

  // Button 2: toggle Glide ON
  forms.setNextResponse({ canceled: false, selection: 2 });
  await openSurvivalMenu(op, registry, aura, forms.createForm);
  assert.equal(registry.getState(op.id).glide, true);

  // Button 3: toggle Rocketless Elytra Boost.
  forms.setNextResponse({ canceled: false, selection: 3 });
  await openSurvivalMenu(op, registry, aura, forms.createForm);
  assert.equal(registry.getState(op.id).elytraBoost, true);
  assert.match(op.messages.at(-1), /tap Sneak while gliding/i);
  await openSurvivalMenu(op, registry, aura, forms.createForm);
  assert.equal(registry.getState(op.id).elytraBoost, false);
  await openSurvivalMenu(op, registry, aura, forms.createForm);
  assert.equal(registry.getState(op.id).elytraBoost, true);

  forms.setNextResponse({ canceled: false, selection: 4 });
  await openSurvivalMenu(op, registry, aura, forms.createForm);
  assert.deepEqual(registry.getState(op.id), { noFall: false, killAura: false, glide: false, elytraBoost: false });
});

test("example:menu blocks unauthorized ordinary member and non-Survival player without showing toggle UI", async () => {
  const registry = new AbilityRegistry();
  const aura = new KillAuraEngine(registry);
  const forms = createFakeFormFactory({ canceled: false, selection: 0 });

  const member = createFakePlayer({ id: "mem-menu", playerPermissionLevel: 1, gameMode: "Survival" });
  const openedMember = await openSurvivalMenu(member, registry, aura, forms.createForm);
  assert.equal(openedMember, false);
  assert.equal(forms.shownForms.length, 0);
  assert.equal(member.messages.length, 1);
  assert.match(member.messages[0], /authorized|operator|permission/i);

  const creativeOp = createFakePlayer({ id: "op-cre", playerPermissionLevel: 2, gameMode: "Creative" });
  const openedCreative = await openSurvivalMenu(creativeOp, registry, aura, forms.createForm);
  assert.equal(openedCreative, false);
  assert.equal(forms.shownForms.length, 0);
  assert.match(creativeOp.messages[0], /Survival/i);
});

test("example:reset works via direct call and scriptevent (including server reset all)", async () => {
  const registry = new AbilityRegistry();
  const aura = new KillAuraEngine(registry);
  const forms = createFakeFormFactory({ canceled: false, selection: 0 });

  const op1 = createFakePlayer({ id: "op-r1", playerPermissionLevel: 2, gameMode: "Survival" });
  const op2 = createFakePlayer({ id: "op-r2", playerPermissionLevel: 2, gameMode: "Survival" });
  registry.setAbility(op1, "noFall", true);
  registry.setAbility(op2, "killAura", true);

  // Even if op1 loses permissions, reset still clears their state cleanly
  op1.setPlayerPermissionLevel(1);
  handleResetRequest(op1, registry, aura);
  assert.deepEqual(registry.getState(op1.id), { noFall: false, killAura: false, glide: false, elytraBoost: false });
  assert.equal(registry.getState(op2.id).killAura, true);

  // ScriptEvent example:menu opens menu for authorized entity
  op2.setPlayerPermissionLevel(2);
  await handleScriptEvent(
    { id: MENU_ID, message: "", sourceType: "Entity", sourceEntity: op2 },
    registry,
    aura,
    forms.createForm,
  );
  assert.equal(forms.shownForms.length, 1);
  assert.equal(registry.getState(op2.id).noFall, true);

  // ScriptEvent example:reset all from Server resets every player
  await handleScriptEvent(
    { id: RESET_ID, message: "all", sourceType: "Server" },
    registry,
    aura,
    forms.createForm,
  );
  assert.deepEqual(registry.getState(op2.id), { noFall: false, killAura: false, glide: false, elytraBoost: false });
});

test("example:menu dismissal leaves state unchanged and ordinary member cannot trigger reset all", async () => {
  const registry = new AbilityRegistry();
  const aura = new KillAuraEngine(registry);
  const forms = createFakeFormFactory({ canceled: true, selection: undefined });

  const op = createFakePlayer({ id: "op-keep", playerPermissionLevel: 2, gameMode: "Survival" });
  const ordinary = createFakePlayer({ id: "mem-noreset", playerPermissionLevel: 1, gameMode: "Survival" });
  registry.setAbility(op, "noFall", true);

  await openSurvivalMenu(op, registry, aura, forms.createForm);
  assert.equal(registry.getState(op.id).noFall, true);

  const resetAllResult = await handleScriptEvent(
    { id: RESET_ID, message: "all", sourceType: "Entity", sourceEntity: ordinary },
    registry,
    aura,
    forms.createForm,
  );
  assert.equal(resetAllResult, false);
  assert.equal(registry.getState(op.id).noFall, true);
});
