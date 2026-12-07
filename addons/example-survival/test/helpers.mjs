export function createFakeDimension({ entities = [], walls = [] } = {}) {
  let getEntitiesCalls = 0;
  let raycastCalls = 0;

  return {
    id: "minecraft:overworld",
    get stats() {
      return { getEntitiesCalls, raycastCalls };
    },
    setEntities(next) {
      entities = next;
    },
    setWalls(next) {
      walls = next;
    },
    getEntities(options = {}) {
      getEntitiesCalls += 1;
      return entities.filter((entity) => {
        if (options.excludeTypes && options.excludeTypes.includes(entity.typeId)) {
          return false;
        }
        if (options.location && typeof options.maxDistance === "number") {
          const dx = entity.location.x - options.location.x;
          const dy = entity.location.y - options.location.y;
          const dz = entity.location.z - options.location.z;
          // Mirror Bedrock broadphase query slightly beyond maxDistance to verify exact engine check
          if (Math.hypot(dx, dy, dz) > options.maxDistance + 0.5) {
            return false;
          }
        }
        return true;
      });
    },
    getBlockFromRay(origin, direction, options = {}) {
      raycastCalls += 1;
      const maxDistance = options.maxDistance ?? 16;
      let closestHit = undefined;
      let closestDist = Infinity;

      for (const wall of walls) {
        // Wall is an axis-aligned box { min: {x,y,z}, max: {x,y,z}, blockTypeId? }
        const t = intersectRayAABB(origin, direction, wall.min, wall.max);
        if (t !== null && t >= 0 && t <= maxDistance && t < closestDist) {
          closestDist = t;
          const hitX = origin.x + direction.x * t;
          const hitY = origin.y + direction.y * t;
          const hitZ = origin.z + direction.z * t;
          const blockLoc = {
            x: Math.floor(hitX + direction.x * 1e-4),
            y: Math.floor(hitY + direction.y * 1e-4),
            z: Math.floor(hitZ + direction.z * 1e-4),
          };
          closestHit = {
            block: {
              typeId: wall.blockTypeId ?? "minecraft:stone",
              location: blockLoc,
            },
            faceLocation: {
              x: hitX - blockLoc.x,
              y: hitY - blockLoc.y,
              z: hitZ - blockLoc.z,
            },
          };
        }
      }

      return closestHit;
    },
  };
}

function intersectRayAABB(origin, dir, min, max) {
  let tmin = -Infinity;
  let tmax = Infinity;

  for (const axis of ["x", "y", "z"]) {
    const o = origin[axis];
    const d = dir[axis];
    if (Math.abs(d) < 1e-9) {
      if (o < min[axis] || o > max[axis]) return null;
    } else {
      let t1 = (min[axis] - o) / d;
      let t2 = (max[axis] - o) / d;
      if (t1 > t2) [t1, t2] = [t2, t1];
      tmin = Math.max(tmin, t1);
      tmax = Math.min(tmax, t2);
      if (tmin > tmax) return null;
    }
  }

  return tmax >= 0 ? Math.max(0, tmin) : null;
}

export function createFakePlayer({
  id = "player-1",
  name = "Steve",
  gameMode = "Survival",
  playerPermissionLevel = 1,
  commandPermissionLevel = 0,
  tags = [],
  isValid = true,
  location = { x: 0, y: 64, z: 0 },
  headOffsetY = 1.62,
  dimension = createFakeDimension(),
} = {}) {
  const tagSet = new Set(tags);
  const messages = [];
  let currentMode = gameMode;
  let currentPerm = playerPermissionLevel;
  let currentCmdPerm = commandPermissionLevel;
  let valid = isValid;
  let currentDimension = dimension;
  let currentLocation = { ...location };

  return {
    typeId: "minecraft:player",
    id,
    name,
    messages,
    get isValid() {
      return valid;
    },
    setValid(v) {
      valid = v;
    },
    get playerPermissionLevel() {
      return currentPerm;
    },
    setPlayerPermissionLevel(lvl) {
      currentPerm = lvl;
    },
    get commandPermissionLevel() {
      return currentCmdPerm;
    },
    setCommandPermissionLevel(lvl) {
      currentCmdPerm = lvl;
    },
    getGameMode() {
      return currentMode;
    },
    setGameMode(mode) {
      currentMode = mode;
    },
    hasTag(tag) {
      return tagSet.has(tag);
    },
    addTag(tag) {
      tagSet.add(tag);
    },
    removeTag(tag) {
      tagSet.delete(tag);
    },
    get location() {
      return { ...currentLocation };
    },
    setLocation(loc) {
      currentLocation = { ...loc };
    },
    getHeadLocation() {
      return {
        x: currentLocation.x,
        y: currentLocation.y + headOffsetY,
        z: currentLocation.z,
      };
    },
    get dimension() {
      return currentDimension;
    },
    setDimension(dim) {
      currentDimension = dim;
    },
    sendMessage(msg) {
      messages.push(String(msg));
    },
  };
}

export function createFakeEntity({
  id = "entity-1",
  typeId = "minecraft:zombie",
  location = { x: 2, y: 64, z: 0 },
  headOffsetY = 1.5,
  isValid = true,
  components = {},
  health = 20,
  onApplyDamage = null,
} = {}) {
  let valid = isValid;
  let currentHealth = health;
  const damageLog = [];

  const compMap = new Map(Object.entries(components));
  if (!compMap.has("minecraft:health")) {
    compMap.set("minecraft:health", {
      get currentValue() {
        return currentHealth;
      },
    });
  }

  return {
    id,
    typeId,
    damageLog,
    get isValid() {
      return valid;
    },
    setValid(v) {
      valid = v;
    },
    get health() {
      return currentHealth;
    },
    get location() {
      return { ...location };
    },
    getHeadLocation() {
      return {
        x: location.x,
        y: location.y + headOffsetY,
        z: location.z,
      };
    },
    hasComponent(componentId) {
      return compMap.has(componentId);
    },
    getComponent(componentId) {
      return compMap.get(componentId);
    },
    applyDamage(amount, options) {
      if (!valid) {
        throw new Error("Entity is no longer valid");
      }
      if (onApplyDamage) {
        const res = onApplyDamage(amount, options);
        if (res === false) return false;
      }
      currentHealth = Math.max(0, currentHealth - amount);
      damageLog.push({ amount, options });
      return true;
    },
  };
}

export function createHurtEvent({ hurtEntity, cause = "fall", damage = 6, damagingEntity } = {}) {
  return {
    cancel: false,
    damage,
    hurtEntity,
    damageSource: {
      cause,
      damagingEntity,
    },
  };
}

export function createFakeFormFactory(nextResponse = { canceled: false, selection: 0 }) {
  const shownForms = [];
  let response = nextResponse;

  return {
    shownForms,
    setNextResponse(next) {
      response = next;
    },
    createForm() {
      const formState = {
        titleText: "",
        bodyText: "",
        buttons: [],
        shownTo: null,
      };
      const api = {
        title(text) {
          formState.titleText = text;
          return api;
        },
        body(text) {
          formState.bodyText = text;
          return api;
        },
        button(text) {
          formState.buttons.push(text);
          return api;
        },
        async show(player) {
          formState.shownTo = player;
          shownForms.push(formState);
          return typeof response === "function" ? response(player, formState) : response;
        },
      };
      return api;
    },
  };
}
