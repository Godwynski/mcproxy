import { AbilityRegistry, type PolicyPlayerLike } from "./policy.js";

export interface GlideVector3 {
  readonly x: number;
  readonly y: number;
  readonly z: number;
}

export interface GlideVectorXZ {
  readonly x: number;
  readonly z: number;
}

export interface GlideRayHit {
  readonly block: { readonly location: GlideVector3 };
  readonly faceLocation?: GlideVector3;
}

export interface GlideDimensionLike {
  getBlockFromRay(
    location: GlideVector3,
    direction: GlideVector3,
    options?: { maxDistance?: number; includePassableBlocks?: boolean; includeLiquidBlocks?: boolean },
  ): GlideRayHit | undefined;
}

export interface GlidePlayerLike extends PolicyPlayerLike {
  readonly location: GlideVector3;
  readonly isOnGround: boolean;
  readonly isInWater?: boolean;
  readonly dimension: GlideDimensionLike;
  getViewDirection(): GlideVector3;
  applyKnockback(horizontalForce: GlideVectorXZ, verticalStrength: number): void;
  addEffect(effectType: string, duration: number, options?: { amplifier?: number; showParticles?: boolean }): unknown;
  sendMessage(message: string): void;
}

export interface GlideConfig {
  /** Maximum height above ground (blocks) at which upward lift is permitted. */
  readonly maxAltitudeAGL: number;
  /** Horizontal glide force applied along the player's XZ view direction. */
  readonly horizontalForce: number;
  /** Gentle upward vertical strength when below maxAltitudeAGL. */
  readonly liftStrength: number;
  /** Tick interval between glide pulses per player. */
  readonly pulseIntervalTicks: number;
  /** Slow Falling duration (ticks) applied for predictable safe landing. */
  readonly slowFallingTicks: number;
}

export const DEFAULT_GLIDE_CONFIG: GlideConfig = {
  maxAltitudeAGL: 16,
  horizontalForce: 0.65,
  liftStrength: 0.16,
  pulseIntervalTicks: 4,
  slowFallingTicks: 40,
};

export interface GlideTickResult {
  readonly playerId: string;
  readonly action: "glided" | "capped" | "grounded" | "cooldown" | "inactive";
  readonly altitudeAGL?: number;
}

/**
 * Bounded, stable-API Survival movement alternative to native `mayfly` hover.
 *
 * Uses only documented @minecraft/server 2.x APIs:
 * - `applyKnockback({ x, z }, verticalStrength)` (2.x VectorXZ signature)
 * - `addEffect("slow_falling", ...)` for predictable landing
 * - downward `dimension.getBlockFromRay` to enforce an altitude-above-ground cap
 * - instant touch-safe cancellation via Sneak button press (`cancelForPlayer`) or `/example:reset`.
 */
export class GlideEngine<P extends GlidePlayerLike = GlidePlayerLike> {
  private readonly registry: AbilityRegistry;
  private readonly config: GlideConfig;
  private readonly lastPulseTick = new Map<string, number>();

  constructor(registry: AbilityRegistry, config: Partial<GlideConfig> = {}) {
    this.registry = registry;
    this.config = { ...DEFAULT_GLIDE_CONFIG, ...config };
  }

  clearPlayer(playerId: string): void {
    this.lastPulseTick.delete(playerId);
  }

  clearAll(): void {
    this.lastPulseTick.clear();
  }

  /**
   * Immediately cancels Glide for `player` (e.g., on touch-friendly Sneak press).
   * Applies a short Slow Falling cushion if airborne so landing stays predictable and safe.
   */
  cancelForPlayer(player: P): boolean {
    const wasEnabled = this.registry.getState(player.id).glide;
    this.registry.setAbility(player, "glide", false);
    this.lastPulseTick.delete(player.id);
    if (wasEnabled && player.isValid) {
      if (!player.isOnGround) {
        player.addEffect("slow_falling", this.config.slowFallingTicks, {
          amplifier: 0,
          showParticles: false,
        });
      }
      player.sendMessage("[Example] Glide cancelled (safe landing active).");
    }
    return wasEnabled;
  }

  /**
   * Measures altitude above the nearest solid/liquid surface below `player`.
   * Returns Infinity if no ground is detected within `maxAltitudeAGL + 2` blocks.
   */
  measureAltitudeAGL(player: P): number {
    const maxRay = this.config.maxAltitudeAGL + 2;
    const hit = player.dimension.getBlockFromRay(
      player.location,
      { x: 0, y: -1, z: 0 },
      { maxDistance: maxRay, includePassableBlocks: false, includeLiquidBlocks: true },
    );
    if (!hit) {
      return Number.POSITIVE_INFINITY;
    }
    const relY = hit.faceLocation ? Math.min(1, Math.max(0, hit.faceLocation.y)) : 1;
    const groundY = hit.block.location.y + relY;
    return Math.max(0, player.location.y - groundY);
  }

  tick(currentTick: number, players: readonly P[]): GlideTickResult[] {
    if (!this.registry.hasEnabledPlayers("glide")) {
      return [];
    }

    const results: GlideTickResult[] = [];
    for (const player of players) {
      if (!this.registry.isAbilityActiveFor(player, "glide")) {
        this.lastPulseTick.delete(player.id);
        continue;
      }

      if (player.isOnGround || player.isInWater) {
        results.push({ playerId: player.id, action: "grounded", altitudeAGL: 0 });
        continue;
      }

      const prev = this.lastPulseTick.get(player.id);
      if (prev !== undefined && currentTick - prev < this.config.pulseIntervalTicks) {
        results.push({ playerId: player.id, action: "cooldown" });
        continue;
      }

      const agl = this.measureAltitudeAGL(player);
      // Always refresh Slow Falling while gliding so descent is smooth and predictable.
      player.addEffect("slow_falling", this.config.slowFallingTicks, {
        amplifier: 0,
        showParticles: false,
      });

      const view = player.getViewDirection();
      const horizLen = Math.hypot(view.x, view.z);
      const forceX = horizLen > 1e-6 ? (view.x / horizLen) * this.config.horizontalForce : 0;
      const forceZ = horizLen > 1e-6 ? (view.z / horizLen) * this.config.horizontalForce : 0;

      // Enforce strict altitude bound: never apply upward lift at or above maxAltitudeAGL
      // or over void/unbounded drops where no ground is found within range.
      const withinBound = Number.isFinite(agl) && agl < this.config.maxAltitudeAGL;
      const verticalStrength = withinBound ? this.config.liftStrength : 0;

      player.applyKnockback({ x: forceX, z: forceZ }, verticalStrength);
      this.lastPulseTick.set(player.id, currentTick);
      results.push({
        playerId: player.id,
        action: withinBound ? "glided" : "capped",
        altitudeAGL: agl,
      });
    }

    return results;
  }
}
