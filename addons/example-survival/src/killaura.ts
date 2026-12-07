import { AbilityRegistry, type PolicyPlayerLike } from "./policy.js";

export interface Vector3Like {
  readonly x: number;
  readonly y: number;
  readonly z: number;
}

export interface HealthComponentLike {
  readonly currentValue: number;
}

export interface TameableComponentLike {
  readonly isTamed?: boolean;
}

export interface AuraEntityLike<TAttacker = unknown, TCause extends string = string> {
  readonly id: string;
  readonly typeId: string;
  readonly isValid: boolean;
  readonly location: Vector3Like;
  getHeadLocation?(): Vector3Like;
  hasComponent(componentId: string): boolean;
  getComponent(componentId: string): unknown;
  applyDamage(
    amount: number,
    options: {
      cause: TCause;
      damagingEntity?: TAttacker;
    },
  ): boolean;
}

export interface BlockRaycastHitLike {
  readonly block?: { readonly location: Vector3Like };
  readonly faceLocation: Vector3Like;
}

export interface AuraDimensionLike<TAttacker = unknown, TCause extends string = string> {
  getEntities(options?: {
    location?: Vector3Like;
    maxDistance?: number;
    excludeTypes?: string[];
  }): AuraEntityLike<TAttacker, TCause>[];
  getBlockFromRay(
    location: Vector3Like,
    direction: Vector3Like,
    options?: {
      maxDistance?: number;
      includeLiquidBlocks?: boolean;
      includePassableBlocks?: boolean;
    },
  ): BlockRaycastHitLike | undefined;
}

export interface AuraPlayerLike<TAttacker = unknown, TCause extends string = string>
  extends PolicyPlayerLike {
  readonly location: Vector3Like;
  readonly dimension: AuraDimensionLike<TAttacker, TCause>;
  getHeadLocation(): Vector3Like;
}

export interface KillAuraConfig<TCause extends string = string> {
  readonly radius: number;
  readonly cooldownTicks: number;
  readonly damage: number;
  readonly damageCause: TCause;
  readonly allowlist: ReadonlySet<string>;
}

export interface KillAuraPulseResult {
  readonly playerId: string;
  readonly targetId: string;
  readonly targetTypeId: string;
  readonly distance: number;
  readonly damage: number;
}

/**
 * Strict allowlist of vanilla Bedrock hostile mobs.
 * Explicitly excludes players, villagers, wandering traders, iron/snow golems,
 * neutral bartering/pack mobs (piglin, zombie_pigman, wolf, bee), and all passive/tameable mobs.
 */
export const HOSTILE_MOB_ALLOWLIST: ReadonlySet<string> = new Set([
  "minecraft:blaze",
  "minecraft:bogged",
  "minecraft:breeze",
  "minecraft:cave_spider",
  "minecraft:creaking",
  "minecraft:creeper",
  "minecraft:drowned",
  "minecraft:elder_guardian",
  "minecraft:ender_dragon",
  "minecraft:enderman",
  "minecraft:endermite",
  "minecraft:evocation_illager",
  "minecraft:ghast",
  "minecraft:guardian",
  "minecraft:hoglin",
  "minecraft:husk",
  "minecraft:magma_cube",
  "minecraft:phantom",
  "minecraft:piglin_brute",
  "minecraft:pillager",
  "minecraft:ravager",
  "minecraft:shulker",
  "minecraft:silverfish",
  "minecraft:skeleton",
  "minecraft:slime",
  "minecraft:spider",
  "minecraft:stray",
  "minecraft:vex",
  "minecraft:vindicator",
  "minecraft:warden",
  "minecraft:witch",
  "minecraft:wither",
  "minecraft:wither_skeleton",
  "minecraft:zoglin",
  "minecraft:zombie",
  "minecraft:zombie_villager",
]);

export const DEFAULT_KILLAURA_CONFIG: KillAuraConfig = {
  radius: 3.0,
  cooldownTicks: 10,
  damage: 2,
  damageCause: "entityAttack",
  allowlist: HOSTILE_MOB_ALLOWLIST,
};

export function computeDistance3D(a: Vector3Like, b: Vector3Like): number {
  const dx = b.x - a.x;
  const dy = b.y - a.y;
  const dz = b.z - a.z;
  return Math.hypot(dx, dy, dz);
}

/**
 * Returns true if an entity carries any Bedrock tamed marker/component
 * (`minecraft:is_tamed`, `minecraft:tameable` with `isTamed`, or `minecraft:tamemount` with `isTamed`).
 */
export function isTamedEntity<TAttacker, TCause extends string>(
  entity: AuraEntityLike<TAttacker, TCause>,
): boolean {
  try {
    if (entity.hasComponent("minecraft:is_tamed")) {
      return true;
    }
    const tameable = entity.getComponent("minecraft:tameable") as TameableComponentLike | undefined;
    if (tameable?.isTamed === true) {
      return true;
    }
    const tameMount = entity.getComponent("minecraft:tamemount") as TameableComponentLike | undefined;
    if (tameMount?.isTamed === true) {
      return true;
    }
  } catch {
    // Treat entities throwing on component read as invalid/untargetable
    return true;
  }
  return false;
}

export function isEligibleHostileTarget<TAttacker, TCause extends string>(
  entity: AuraEntityLike<TAttacker, TCause>,
  allowlist: ReadonlySet<string> = HOSTILE_MOB_ALLOWLIST,
): boolean {
  if (!entity.isValid) {
    return false;
  }
  if (entity.typeId === "minecraft:player") {
    return false;
  }
  if (!allowlist.has(entity.typeId)) {
    return false;
  }
  if (isTamedEntity(entity)) {
    return false;
  }
  try {
    const health = entity.getComponent("minecraft:health") as HealthComponentLike | undefined;
    if (health && typeof health.currentValue === "number" && health.currentValue <= 0) {
      return false;
    }
  } catch {
    return false;
  }
  return true;
}

/**
 * Checks line of sight from player head to target head (falling back to target location)
 * using solid-block raycast (`includePassableBlocks: false`, `includeLiquidBlocks: false`).
 */
export function hasLineOfSight<TAttacker, TCause extends string>(
  dimension: AuraDimensionLike<TAttacker, TCause>,
  fromHead: Vector3Like,
  target: AuraEntityLike<TAttacker, TCause>,
): boolean {
  let targetPoint: Vector3Like;
  try {
    targetPoint = typeof target.getHeadLocation === "function" ? target.getHeadLocation() : target.location;
  } catch {
    return false;
  }

  const dx = targetPoint.x - fromHead.x;
  const dy = targetPoint.y - fromHead.y;
  const dz = targetPoint.z - fromHead.z;
  const dist = Math.hypot(dx, dy, dz);
  if (dist <= 1e-6) {
    return true;
  }

  const dir: Vector3Like = { x: dx / dist, y: dy / dist, z: dz / dist };
  const hit = dimension.getBlockFromRay(fromHead, dir, {
    maxDistance: dist,
    includePassableBlocks: false,
    includeLiquidBlocks: false,
  });

  if (!hit) {
    return true;
  }

  const hitPoint: Vector3Like = hit.block
    ? {
        x: hit.block.location.x + hit.faceLocation.x,
        y: hit.block.location.y + hit.faceLocation.y,
        z: hit.block.location.z + hit.faceLocation.z,
      }
    : hit.faceLocation;
  const hitDist = computeDistance3D(fromHead, hitPoint);
  return hitDist >= dist - 0.1;
}

/**
 * Opt-in hostile-mob-only KillAura engine.
 * - Zero world scanning when no player has KillAura enabled.
 * - Single closest visible approved hostile mob per pulse within exact radius (default 3.0 blocks).
 * - Per-player tick cooldown (default 10 ticks) and fixed damage (default 2 HP) attributed to the player.
 */
export class KillAuraEngine<
  TPlayer extends AuraPlayerLike<TPlayer, TCause> = AuraPlayerLike<any, string>,
  TCause extends string = string,
> {
  private readonly registry: AbilityRegistry;
  private readonly config: KillAuraConfig<TCause>;
  private readonly lastAttackTick = new Map<string, number>();

  constructor(
    registry: AbilityRegistry,
    config: Partial<KillAuraConfig<TCause>> = {},
  ) {
    this.registry = registry;
    this.config = {
      radius: config.radius ?? DEFAULT_KILLAURA_CONFIG.radius,
      cooldownTicks: config.cooldownTicks ?? DEFAULT_KILLAURA_CONFIG.cooldownTicks,
      damage: config.damage ?? DEFAULT_KILLAURA_CONFIG.damage,
      damageCause: (config.damageCause ?? DEFAULT_KILLAURA_CONFIG.damageCause) as TCause,
      allowlist: config.allowlist ?? DEFAULT_KILLAURA_CONFIG.allowlist,
    };
  }

  clearPlayer(playerId: string): void {
    this.lastAttackTick.delete(playerId);
  }

  clearAll(): void {
    this.lastAttackTick.clear();
  }

  tick(
    currentTick: number,
    onlinePlayers: readonly TPlayer[],
  ): KillAuraPulseResult[] {
    const enabledIds = this.registry.getEnabledPlayerIds("killAura");
    if (enabledIds.length === 0) {
      return [];
    }

    const playerById = new Map<string, TPlayer>();
    for (const player of onlinePlayers) {
      playerById.set(player.id, player);
    }

    const results: KillAuraPulseResult[] = [];

    for (const playerId of enabledIds) {
      const player = playerById.get(playerId);
      if (!player || !player.isValid) {
        this.registry.onPlayerLeave(playerId);
        this.lastAttackTick.delete(playerId);
        continue;
      }

      if (!this.registry.isAbilityActiveFor(player, "killAura")) {
        this.lastAttackTick.delete(playerId);
        continue;
      }

      const lastTick = this.lastAttackTick.get(playerId);
      if (lastTick !== undefined && currentTick - lastTick < this.config.cooldownTicks) {
        continue;
      }

      const hit = this.strikeClosestHostile(player);
      if (hit) {
        this.lastAttackTick.set(playerId, currentTick);
        results.push(hit);
      }
    }

    return results;
  }

  private strikeClosestHostile(player: TPlayer): KillAuraPulseResult | undefined {
    const playerLocation = player.location;
    const playerHead = player.getHeadLocation();
    const candidates = player.dimension.getEntities({
      location: playerLocation,
      maxDistance: this.config.radius,
      excludeTypes: ["minecraft:player"],
    });

    let bestTarget: AuraEntityLike<TPlayer, TCause> | undefined;
    let bestDistance = Infinity;

    for (const entity of candidates) {
      if (entity.id === player.id) {
        continue;
      }
      if (!isEligibleHostileTarget(entity, this.config.allowlist)) {
        continue;
      }

      const distance = computeDistance3D(playerLocation, entity.location);
      if (distance > this.config.radius) {
        continue;
      }

      if (distance > bestDistance) {
        continue;
      }
      if (distance === bestDistance && bestTarget && entity.id >= bestTarget.id) {
        continue;
      }

      if (!hasLineOfSight(player.dimension, playerHead, entity)) {
        continue;
      }

      bestTarget = entity;
      bestDistance = distance;
    }

    if (!bestTarget || !bestTarget.isValid) {
      return undefined;
    }

    try {
      const applied = bestTarget.applyDamage(this.config.damage, {
        cause: this.config.damageCause,
        damagingEntity: player,
      });
      if (!applied) {
        return undefined;
      }
    } catch {
      return undefined;
    }

    return {
      playerId: player.id,
      targetId: bestTarget.id,
      targetTypeId: bestTarget.typeId,
      distance: bestDistance,
      damage: this.config.damage,
    };
  }
}
