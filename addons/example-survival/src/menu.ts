import {
  AbilityRegistry,
  OWNER_MEMBER_TAG,
  isAuthorized,
  isSurvivalMode,
  type PolicyPlayerLike,
} from "./policy.js";

export const MENU_ID = "example:menu";
export const RESET_ID = "example:reset";

export interface AuraCooldownClearer {
  clearPlayer(playerId: string): void;
  clearAll(): void;
}

export interface MenuPlayerLike extends PolicyPlayerLike {
  sendMessage(message: string): void;
}

export interface MenuFormResponseLike {
  readonly canceled: boolean;
  readonly selection?: number;
}

export interface ActionFormLike<P extends MenuPlayerLike> {
  title(titleText: string): ActionFormLike<P>;
  body(bodyText: string): ActionFormLike<P>;
  button(text: string): ActionFormLike<P>;
  show(player: P): Promise<MenuFormResponseLike>;
}

export type FormFactory<P extends MenuPlayerLike> = () => ActionFormLike<P>;

export interface ScriptEventLike<P extends MenuPlayerLike> {
  readonly id: string;
  readonly message: string;
  readonly sourceType: string;
  readonly sourceEntity?: P | { readonly typeId: string };
}

function formatToggle(label: string, active: boolean): string {
  return `${label}: ${active ? "ON" : "OFF"}`;
}

export function handleResetRequest(
  player: MenuPlayerLike,
  registry: AbilityRegistry,
  auraEngine: AuraCooldownClearer,
): void {
  const hadActive = registry.resetPlayer(player.id);
  auraEngine.clearPlayer(player.id);
  if (player.isValid) {
    player.sendMessage(
      hadActive
        ? "[Example] All Survival abilities have been reset to OFF."
        : "[Example] Survival abilities are already OFF.",
    );
  }
}

export async function openSurvivalMenu<P extends MenuPlayerLike>(
  player: P,
  registry: AbilityRegistry,
  auraEngine: AuraCooldownClearer,
  createForm: FormFactory<P>,
): Promise<boolean> {
  if (!player.isValid) {
    return false;
  }

  if (!isAuthorized(player)) {
    registry.resetPlayer(player.id);
    auraEngine.clearPlayer(player.id);
    player.sendMessage(
      `[Example] Access denied. Operator permission or tag "${OWNER_MEMBER_TAG}" is required.`,
    );
    return false;
  }

  if (!isSurvivalMode(player)) {
    registry.resetPlayer(player.id);
    auraEngine.clearPlayer(player.id);
    player.sendMessage("[Example] Survival abilities are available only in Survival mode.");
    return false;
  }

  const state = registry.getState(player.id);
  const form = createForm()
    .title("Example Survival Abilities")
    .body(
      "Opt-in abilities start OFF on join and reset on respawn, dimension change, or logout.\n" +
        `NoFall: ${state.noFall ? "ON" : "OFF"} | Hostile Aura: ${state.killAura ? "ON" : "OFF"} | Glide: ${state.glide ? "ON" : "OFF"}`,
    )
    .button(formatToggle("NoFall (Fall Damage Only)", state.noFall))
    .button(formatToggle("Hostile Aura (3b / 10t / 2 HP)", state.killAura))
    .button(formatToggle("Glide (Bounded 16b · Sneak cancels)", state.glide))
    .button(formatToggle("Rocketless Elytra Boost (tap Sneak)", state.elytraBoost))
    .button("Reset Abilities");

  const response = await form.show(player);
  if (response.canceled || response.selection === undefined) {
    return true;
  }

  if (response.selection === 0) {
    const result = registry.toggleAbility(player, "noFall");
    if (result.ok) {
      player.sendMessage(`[Example] NoFall is now ${result.enabled ? "ON" : "OFF"}.`);
    } else {
      player.sendMessage(`[Example] Unable to toggle NoFall (${result.reason ?? "denied"}).`);
    }
    return true;
  }

  if (response.selection === 1) {
    const result = registry.toggleAbility(player, "killAura");
    if (!result.enabled) {
      auraEngine.clearPlayer(player.id);
    }
    if (result.ok) {
      player.sendMessage(`[Example] Hostile Aura is now ${result.enabled ? "ON" : "OFF"}.`);
    } else {
      player.sendMessage(`[Example] Unable to toggle Hostile Aura (${result.reason ?? "denied"}).`);
    }
    return true;
  }

  if (response.selection === 2) {
    const result = registry.toggleAbility(player, "glide");
    if (result.ok) {
      player.sendMessage(
        result.enabled
          ? "[Example] Glide is now ON (max 16 blocks AGL; tap Sneak to cancel safely)."
          : "[Example] Glide is now OFF.",
      );
    } else {
      player.sendMessage(`[Example] Unable to toggle Glide (${result.reason ?? "denied"}).`);
    }
    return true;
  }

  if (response.selection === 3) {
    const result = registry.toggleAbility(player, "elytraBoost");
    if (result.ok) {
      player.sendMessage(result.enabled
        ? "[Example] Rocketless Elytra Boost is ON. Tap Sneak while gliding to boost."
        : "[Example] Rocketless Elytra Boost is OFF.");
    } else {
      player.sendMessage(`[Example] Unable to toggle Elytra Boost (${result.reason ?? "denied"}).`);
    }
    return true;
  }

  if (response.selection === 4) {
    handleResetRequest(player, registry, auraEngine);
    return true;
  }

  return true;
}

function isMenuPlayer<P extends MenuPlayerLike>(entity: unknown): entity is P {
  if (!entity || typeof entity !== "object") {
    return false;
  }
  const candidate = entity as Partial<MenuPlayerLike & { typeId: string }>;
  return (
    candidate.typeId === "minecraft:player" &&
    typeof candidate.id === "string" &&
    typeof candidate.sendMessage === "function" &&
    typeof candidate.getGameMode === "function" &&
    typeof candidate.hasTag === "function"
  );
}

export async function handleScriptEvent<P extends MenuPlayerLike>(
  event: ScriptEventLike<P>,
  registry: AbilityRegistry,
  auraEngine: AuraCooldownClearer,
  createForm: FormFactory<P>,
): Promise<boolean> {
  if (event.id === MENU_ID) {
    if (isMenuPlayer<P>(event.sourceEntity)) {
      return openSurvivalMenu(event.sourceEntity, registry, auraEngine, createForm);
    }
    return false;
  }

  if (event.id === RESET_ID) {
    const trimmed = event.message.trim().toLowerCase();
    if (trimmed === "all") {
      const canResetAll =
        event.sourceType === "Server" ||
        (isMenuPlayer<P>(event.sourceEntity) && isAuthorized(event.sourceEntity));
      if (canResetAll) {
        registry.resetAll();
        auraEngine.clearAll();
        if (isMenuPlayer<P>(event.sourceEntity) && event.sourceEntity.isValid) {
          event.sourceEntity.sendMessage("[Example] Reset Survival abilities for all players.");
        }
        return true;
      }
      return false;
    }

    if (isMenuPlayer<P>(event.sourceEntity)) {
      handleResetRequest(event.sourceEntity, registry, auraEngine);
      return true;
    }
    return false;
  }

  return false;
}
