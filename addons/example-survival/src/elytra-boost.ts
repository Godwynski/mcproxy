import type { GlideVector3 } from "./glide.js";
import type { AbilityRegistry, PolicyPlayerLike } from "./policy.js";

interface ElytraPlayer extends PolicyPlayerLike {
  readonly isGliding: boolean;
  readonly isOnGround: boolean;
  getVelocity(): GlideVector3;
  getViewDirection(): GlideVector3;
  applyImpulse(impulse: GlideVector3): void;
}

const COOLDOWN_TICKS = 20;
const IMPULSE = 0.7;
const SPEED_CAP = 2.2;

export class ElytraBoost {
  private readonly lastBoost = new Map<string, number>();

  constructor(private readonly registry: AbilityRegistry) {}

  clearPlayer(playerId: string): void {
    this.lastBoost.delete(playerId);
  }

  clearAll(): void {
    this.lastBoost.clear();
  }

  onButton(player: ElytraPlayer, button: string, state: string, tick: number): boolean {
    if (button !== "Sneak" || state !== "Pressed") return false;
    if (!this.registry.isAbilityActiveFor(player, "elytraBoost")) {
      this.clearPlayer(player.id);
      return false;
    }
    if (!player.isGliding || player.isOnGround) return false;
    const previous = this.lastBoost.get(player.id);
    if (previous !== undefined && tick - previous < COOLDOWN_TICKS) return false;

    try {
      const velocity = player.getVelocity();
      const speed = Math.hypot(velocity.x, velocity.y, velocity.z);
      const strength = Math.min(IMPULSE, SPEED_CAP - speed);
      if (!Number.isFinite(strength) || strength <= 0) return false;

      const view = player.getViewDirection();
      const length = Math.hypot(view.x, view.y, view.z);
      if (!Number.isFinite(length) || length <= 0) return false;
      const scale = strength / length;
      player.applyImpulse({ x: view.x * scale, y: view.y * scale, z: view.z * scale });
    } catch {
      return false;
    }
    this.lastBoost.set(player.id, tick);
    return true;
  }
}
