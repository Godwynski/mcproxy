import { AbilityRegistry, type PolicyPlayerLike } from "./policy.js";

export interface HurtEntityLike {
  readonly typeId: string;
  readonly isValid: boolean;
}

export interface HurtDamageSourceLike {
  readonly cause: string;
}

export interface HurtBeforeEventLike {
  cancel: boolean;
  readonly damage: number;
  readonly hurtEntity: HurtEntityLike;
  readonly damageSource: HurtDamageSourceLike;
}

export type NoFallDecisionReason =
  | "non_fall_cause"
  | "non_player"
  | "not_enabled_or_ineligible"
  | "cancelled_fall";

export interface NoFallDecision {
  readonly cancelled: boolean;
  readonly reason: NoFallDecisionReason;
}

function isPlayerEntity(entity: HurtEntityLike): entity is HurtEntityLike & PolicyPlayerLike {
  if (entity.typeId !== "minecraft:player") {
    return false;
  }
  const candidate = entity as Partial<PolicyPlayerLike>;
  return (
    typeof candidate.id === "string" &&
    typeof candidate.getGameMode === "function" &&
    typeof candidate.hasTag === "function"
  );
}

/**
 * Pure read-only handler for stable `world.beforeEvents.entityHurt`.
 *
 * Cancels ONLY `cause === "fall"` damage for a valid, authorized, opted-in Survival player.
 * All other damage causes (mob attack, lava, fire, fireTick, explosions, void, drowning,
 * suffocation, magic, projectiles, etc.), other players, and non-player entities are left
 * completely untouched.
 */
export function handleEntityHurtBefore(
  event: HurtBeforeEventLike,
  registry: AbilityRegistry,
): NoFallDecision {
  if (event.damageSource.cause !== "fall") {
    return { cancelled: false, reason: "non_fall_cause" };
  }

  if (!isPlayerEntity(event.hurtEntity)) {
    return { cancelled: false, reason: "non_player" };
  }

  if (!registry.isAbilityActiveFor(event.hurtEntity, "noFall")) {
    return { cancelled: false, reason: "not_enabled_or_ineligible" };
  }

  event.cancel = true;
  return { cancelled: true, reason: "cancelled_fall" };
}
