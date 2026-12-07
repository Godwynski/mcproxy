import {
  ButtonState,
  CommandPermissionLevel,
  CustomCommandSource,
  CustomCommandStatus,
  EntityDamageCause,
  InputButton,
  Player,
  system,
  world,
} from "@minecraft/server";
import { ActionFormData } from "@minecraft/server-ui";
import { ElytraBoost } from "./elytra-boost.js";
import { GlideEngine } from "./glide.js";
import { KillAuraEngine } from "./killaura.js";
import {
  MENU_ID,
  RESET_ID,
  handleResetRequest,
  handleScriptEvent,
  openSurvivalMenu,
} from "./menu.js";
import { handleEntityHurtBefore } from "./nofall.js";
import { AbilityRegistry } from "./policy.js";

const registry = new AbilityRegistry();
const auraEngine = new KillAuraEngine<Player, EntityDamageCause>(registry, {
  damageCause: EntityDamageCause.entityAttack,
});
const glideEngine = new GlideEngine<Player>(registry);
const elytraBoost = new ElytraBoost(registry);

const cooldownCleaner = {
  clearPlayer(playerId: string) {
    auraEngine.clearPlayer(playerId);
    glideEngine.clearPlayer(playerId);
    elytraBoost.clearPlayer(playerId);
  },
  clearAll() {
    auraEngine.clearAll();
    glideEngine.clearAll();
    elytraBoost.clearAll();
  },
};

const createMenuForm = () => new ActionFormData();

// 1. NoFall: stable read-only beforeEvents.entityHurt (fall damage only)
world.beforeEvents.entityHurt.subscribe(
  (event) => {
    handleEntityHurtBefore(event, registry);
  },
  {
    allowedDamageCauses: [EntityDamageCause.fall],
  },
);

// 2. Full lifecycle cleanup: logout, join/respawn, dimension change, gamemode change
world.afterEvents.playerLeave.subscribe((event) => {
  registry.onPlayerLeave(event.playerId);
  cooldownCleaner.clearPlayer(event.playerId);
});

world.afterEvents.playerSpawn.subscribe((event) => {
  registry.onPlayerSpawn(event.player, event.initialSpawn);
  cooldownCleaner.clearPlayer(event.player.id);
});

world.afterEvents.playerDimensionChange.subscribe((event) => {
  registry.onPlayerDimensionChange(event.player.id);
  cooldownCleaner.clearPlayer(event.player.id);
});

world.afterEvents.playerGameModeChange.subscribe((event) => {
  if (registry.onPlayerGameModeChange(event.player.id, event.toGameMode)) {
    cooldownCleaner.clearPlayer(event.player.id);
  }
});

// 3. Sneak boosts an opted-in Elytra pilot and otherwise cancels Bounded Glide.
world.afterEvents.playerButtonInput.subscribe((event) => {
  if (event.button !== InputButton.Sneak || event.newButtonState !== ButtonState.Pressed) return;
  const state = registry.getState(event.player.id);
  if (event.player.isGliding && state.elytraBoost) {
    elytraBoost.onButton(event.player, event.button, event.newButtonState, system.currentTick);
  } else if (state.glide) {
    glideEngine.cancelForPlayer(event.player);
  }
});

// 4. Opt-in Hostile Aura & Glide loop: zero work when no player has an active tick ability
system.runInterval(() => {
  const auraActive = registry.hasEnabledPlayers("killAura");
  const glideActive = registry.hasEnabledPlayers("glide");
  if (!auraActive && !glideActive) {
    return;
  }
  const players = world.getAllPlayers();
  if (auraActive) {
    auraEngine.tick(system.currentTick, players);
  }
  if (glideActive) {
    glideEngine.tick(system.currentTick, players);
  }
}, 1);

// 5. ScriptEvent entry points (/scriptevent example:menu, /scriptevent example:reset)
system.afterEvents.scriptEventReceive.subscribe((event) => {
  if (event.id !== MENU_ID && event.id !== RESET_ID) {
    return;
  }
  void handleScriptEvent(
    {
      id: event.id,
      message: event.message,
      sourceType: event.sourceType,
      sourceEntity: event.sourceEntity instanceof Player ? event.sourceEntity : undefined,
    },
    registry,
    cooldownCleaner,
    createMenuForm,
  );
});

// 6. Native stable Custom Commands (/example:menu and /example:reset)
system.beforeEvents.startup.subscribe((event) => {
  event.customCommandRegistry.registerCommand(
    {
      name: MENU_ID,
      description: "Open the Example Survival abilities menu (authorized Survival players).",
      permissionLevel: CommandPermissionLevel.Any,
      cheatsRequired: false,
    },
    (origin) => {
      if (origin.sourceType !== CustomCommandSource.Entity || !(origin.sourceEntity instanceof Player)) {
        return {
          status: CustomCommandStatus.Failure,
          message: "example:menu must be run by a player.",
        };
      }
      const player = origin.sourceEntity;
      system.run(() => {
        void openSurvivalMenu(player, registry, cooldownCleaner, createMenuForm);
      });
      return { status: CustomCommandStatus.Success };
    },
  );

  event.customCommandRegistry.registerCommand(
    {
      name: RESET_ID,
      description: "Immediately disable and reset all active Example Survival abilities.",
      permissionLevel: CommandPermissionLevel.Any,
      cheatsRequired: false,
    },
    (origin) => {
      if (origin.sourceType === CustomCommandSource.Server) {
        system.run(() => {
          registry.resetAll();
          cooldownCleaner.clearAll();
        });
        return {
          status: CustomCommandStatus.Success,
          message: "Reset Example Survival abilities for all players.",
        };
      }

      if (origin.sourceType !== CustomCommandSource.Entity || !(origin.sourceEntity instanceof Player)) {
        return {
          status: CustomCommandStatus.Failure,
          message: "example:reset must be run by a player or server.",
        };
      }

      const player = origin.sourceEntity;
      system.run(() => {
        handleResetRequest(player, registry, cooldownCleaner);
      });
      return { status: CustomCommandStatus.Success };
    },
  );
});
