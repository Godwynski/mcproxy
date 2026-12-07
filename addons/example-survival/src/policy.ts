export const OWNER_MEMBER_TAG = "example:member";
export const OWNER_ADMIN_TAG = "example:admin";
export const DEFAULT_ALLOWED_TAGS: readonly string[] = [OWNER_MEMBER_TAG, OWNER_ADMIN_TAG];

/**
 * Mirrors @minecraft/server PlayerPermissionLevel numeric values:
 * Visitor = 0, Member = 1, Operator = 2, Custom = 3.
 */
export const PERMISSION_OPERATOR = 2;

/**
 * Mirrors @minecraft/server CommandPermissionLevel numeric values:
 * Any = 0, GameDirectors = 1, Admin = 2, Host = 3, Owner = 4.
 */
export const COMMAND_PERMISSION_MIN_OPERATOR = 1;

export type AbilityKey = keyof PlayerAbilityState;

export interface PolicyPlayerLike {
  readonly id: string;
  readonly name: string;
  readonly isValid: boolean;
  readonly playerPermissionLevel?: number;
  readonly commandPermissionLevel?: number;
  getGameMode(): string;
  hasTag(tag: string): boolean;
}

export interface AuthorizationOptions {
  readonly allowedTags?: readonly string[];
}

export interface PlayerAbilityState {
  noFall: boolean;
  killAura: boolean;
  glide: boolean;
  elytraBoost: boolean;
}

const DEFAULT_STATE: Readonly<PlayerAbilityState> = {
  noFall: false, killAura: false, glide: false, elytraBoost: false,
};

export type AbilityRejectReason = "invalid" | "unauthorized" | "not_survival";

export interface SetAbilityResult {
  readonly ok: boolean;
  readonly enabled: boolean;
  readonly reason?: AbilityRejectReason;
}

/**
 * Checks whether a player is authorized to use opt-in Survival abilities.
 *
 * Realm & BDS compatibility notes:
 * - On Realms and hosted worlds, operators have `playerPermissionLevel === 2` (Operator).
 * - On Bedrock Dedicated Server (BDS), operator status is also reflected via
 *   `commandPermissionLevel >= 1` (GameDirectors / Admin / Host / Owner).
 * - For trusted non-op Survival members, the owner can grant explicit access via
 *   `/tag <player> add example:member` (or `example:admin`) without granting
 *   broad Operator command access.
 */
export function isAuthorized(
  player: PolicyPlayerLike,
  options: AuthorizationOptions = {},
): boolean {
  if (!player.isValid) {
    return false;
  }

  if (player.playerPermissionLevel === PERMISSION_OPERATOR) {
    return true;
  }

  if (
    typeof player.commandPermissionLevel === "number" &&
    player.commandPermissionLevel >= COMMAND_PERMISSION_MIN_OPERATOR
  ) {
    return true;
  }

  const tags = options.allowedTags ?? DEFAULT_ALLOWED_TAGS;
  for (const tag of tags) {
    if (player.hasTag(tag)) {
      return true;
    }
  }

  return false;
}

/**
 * Returns true only when the player is valid and currently in Survival mode
 * (`GameMode.Survival === "Survival"` in @minecraft/server 2.x).
 */
export function isSurvivalMode(player: PolicyPlayerLike): boolean {
  if (!player.isValid) {
    return false;
  }
  return player.getGameMode() === "Survival";
}

export function canUseSurvivalAbility(
  player: PolicyPlayerLike,
  options: AuthorizationOptions = {},
): boolean {
  return isAuthorized(player, options) && isSurvivalMode(player);
}

/**
 * Per-player opt-in ability registry keyed strictly by stable `player.id`.
 * All abilities start disabled on join and are revoked on logout, permission loss,
 * gamemode change, respawn, dimension change, or explicit reset.
 */
export class AbilityRegistry {
  private readonly states = new Map<string, PlayerAbilityState>();
  private readonly authOptions: AuthorizationOptions;

  constructor(authOptions: AuthorizationOptions = {}) {
    this.authOptions = authOptions;
  }

  getState(playerId: string): Readonly<PlayerAbilityState> {
    return { ...(this.states.get(playerId) ?? DEFAULT_STATE) };
  }

  setAbility(player: PolicyPlayerLike, ability: AbilityKey, enabled: boolean): SetAbilityResult {
    if (!enabled) {
      const existing = this.states.get(player.id);
      if (existing) {
        existing[ability] = false;
        if (!Object.values(existing).some(Boolean)) {
          this.states.delete(player.id);
        }
      }
      return { ok: true, enabled: false };
    }

    if (!player.isValid) {
      this.states.delete(player.id);
      return { ok: false, enabled: false, reason: "invalid" };
    }

    if (!isAuthorized(player, this.authOptions)) {
      this.states.delete(player.id);
      return { ok: false, enabled: false, reason: "unauthorized" };
    }

    if (!isSurvivalMode(player)) {
      this.states.delete(player.id);
      return { ok: false, enabled: false, reason: "not_survival" };
    }

    const state = this.states.get(player.id) ?? { ...DEFAULT_STATE };
    state[ability] = true;
    this.states.set(player.id, state);
    return { ok: true, enabled: true };
  }

  toggleAbility(player: PolicyPlayerLike, ability: AbilityKey): SetAbilityResult {
    const current = this.getState(player.id)[ability];
    return this.setAbility(player, ability, !current);
  }

  /**
   * Evaluates whether an ability is currently active for `player`.
   * If the player had opted in but has since lost validity, authorization, or Survival mode,
   * their stored state is immediately revoked so abilities never silently resume later.
   */
  isAbilityActiveFor(player: PolicyPlayerLike, ability: AbilityKey): boolean {
    const state = this.states.get(player.id);
    if (!state || !state[ability]) {
      return false;
    }

    if (!player.isValid || !isAuthorized(player, this.authOptions) || !isSurvivalMode(player)) {
      this.states.delete(player.id);
      return false;
    }

    return true;
  }

  hasEnabledPlayers(ability: AbilityKey): boolean {
    for (const state of this.states.values()) {
      if (state[ability]) {
        return true;
      }
    }
    return false;
  }

  getEnabledPlayerIds(ability: AbilityKey): string[] {
    const ids: string[] = [];
    for (const [playerId, state] of this.states.entries()) {
      if (state[ability]) {
        ids.push(playerId);
      }
    }
    return ids;
  }

  onPlayerLeave(playerId: string): boolean {
    return this.states.delete(playerId);
  }

  onPlayerSpawn(player: PolicyPlayerLike, _initialSpawn: boolean): boolean {
    return this.states.delete(player.id);
  }

  onPlayerDimensionChange(playerId: string): boolean {
    return this.states.delete(playerId);
  }

  onPlayerGameModeChange(playerId: string, toGameMode: string): boolean {
    if (toGameMode !== "Survival") {
      return this.states.delete(playerId);
    }
    return false;
  }

  resetPlayer(playerId: string): boolean {
    return this.states.delete(playerId);
  }

  resetAll(): number {
    const count = this.states.size;
    this.states.clear();
    return count;
  }
}
