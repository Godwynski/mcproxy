package hack

import (
	"math"
	"sort"
	"strings"

	"github.com/go-gl/mathgl/mgl32"
)

const (
	targetPrioClosest      = "closest"
	targetPrioLowestHealth = "lowest_health"
	targetPrioCrosshair    = "crosshair"
)

// StringSetting is a free-text Setting (rendered as a text input in ClickGUI).
type StringSetting struct {
	id, name string
	Value    string
}

func (s *StringSetting) ID() string     { return s.id }
func (s *StringSetting) Name() string   { return s.name }
func (s *StringSetting) String() string { return s.Value }
func (s *StringSetting) Set(v string) error {
	s.Value = strings.TrimSpace(v)
	return nil
}

// textSetting adds a StringSetting to Base without modifying module.go.
func (b *Base) textSetting(id, name, def string) *StringSetting {
	s := &StringSetting{id: id, name: name, Value: def}
	b.settings = append(b.settings, s)
	return s
}

// targetOpts configures module-specific defaults for a shared targetFilter.
type targetOpts struct {
	players, hostile, passive bool
	rangeDef, rangeMin        float64
	rangeMax, rangeStep       float64
	ignoreFriends             bool
}

// targetFilter holds shared entity filtering and sorting settings.
type targetFilter struct {
	rng           *FloatSetting
	players       *BoolSetting
	hostile       *BoolSetting
	passive       *BoolSetting
	fov           *FloatSetting
	priority      *EnumSetting
	ignoreFriends *BoolSetting
	blacklist     *StringSetting
}

func (b *Base) targetSettings(players, hostile, passive bool) targetFilter {
	return targetFilter{
		players: b.Bool("players", "Players", players),
		hostile: b.Bool("hostile", "Hostile mobs", hostile),
		passive: b.Bool("passive", "Passive mobs", passive),
	}
}

func (b *Base) richTargetSettings(opts targetOpts) targetFilter {
	return targetFilter{
		rng:           b.Float("range", "Range", opts.rangeDef, opts.rangeMin, opts.rangeMax, opts.rangeStep),
		players:       b.Bool("players", "Players", opts.players),
		hostile:       b.Bool("hostile", "Hostile mobs", opts.hostile),
		passive:       b.Bool("passive", "Passive mobs", opts.passive),
		fov:           b.Float("fov", "FOV", 360, 10, 360, 5),
		priority:      b.Enum("priority", "Priority", targetPrioClosest, targetPrioClosest, targetPrioLowestHealth, targetPrioCrosshair),
		ignoreFriends: b.Bool("ignore_friends", "Ignore friends", opts.ignoreFriends),
		blacklist:     b.textSetting("blacklist", "Blacklist", ""),
	}
}

// match reports whether e is a living player or mob the user ticked.
func (f targetFilter) match(e *Entity) bool {
	switch {
	case e.IsPlayer:
		return f.players.Value
	case !e.IsLiving():
		return false
	case e.IsHostile():
		return f.hostile.Value
	default:
		return f.passive.Value
	}
}

// parseTargetBlacklist parses a comma-separated blacklist string into lowercase tokens.
func parseTargetBlacklist(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		tok := strings.ToLower(strings.TrimSpace(p))
		if tok != "" {
			out = append(out, tok)
		}
	}
	return out
}

func targetMatchesBlacklist(e *Entity, tokens []string) bool {
	if len(tokens) == 0 {
		return false
	}
	nameLower := strings.ToLower(strings.TrimSpace(e.Name))
	nameShort := strings.TrimPrefix(nameLower, "minecraft:")
	typeLower := strings.ToLower(strings.TrimSpace(e.Type))
	typeShort := strings.TrimPrefix(typeLower, "minecraft:")
	for _, tok := range tokens {
		tokShort := strings.TrimPrefix(tok, "minecraft:")
		if nameLower != "" && (nameLower == tok || nameShort == tokShort) {
			return true
		}
		if typeLower != "" && (typeLower == tok || typeShort == tokShort) {
			return true
		}
	}
	return false
}

// targetEntityCenter returns the approximate 3D center of e's hitbox.
func targetEntityCenter(e *Entity) mgl32.Vec3 {
	if e.IsItem() {
		return e.Pos.Add(mgl32.Vec3{0, 0.2, 0})
	}
	feet := e.Pos
	if e.IsPlayer {
		feet = feet.Sub(mgl32.Vec3{0, EyeHeight, 0})
	}
	return feet.Add(mgl32.Vec3{0, 0.9, 0})
}

// targetAngle returns the angle in degrees [0, 180] between the player's look direction and e.
func targetAngle(w *World, e *Entity) float64 {
	delta := targetEntityCenter(e).Sub(w.Self.Pos)
	if delta.Len() < 1e-6 {
		return 0
	}
	look := LookVector(w.Self.Yaw, w.Self.Pitch)
	dot := float64(look.Dot(delta.Normalize()))
	if dot > 1 {
		dot = 1
	} else if dot < -1 {
		dot = -1
	}
	return math.Acos(dot) * 180 / math.Pi
}

// allowWorld checks friend skipping, blacklist, and FOV for an entity.
func (f targetFilter) allowWorld(w *World, e *Entity, blacklist []string) bool {
	if f.ignoreFriends != nil && f.ignoreFriends.Value && IsFriend(e.Name) {
		return false
	}
	if len(blacklist) > 0 && targetMatchesBlacklist(e, blacklist) {
		return false
	}
	if f.fov != nil && f.fov.Value < 360 {
		if targetAngle(w, e) > f.fov.Value/2 {
			return false
		}
	}
	return true
}

// selectTargets returns entities matching f (and optional extra predicate) within f.rng,
// ordered by f.priority. When customKeep is non-nil, it replaces f.match for entity-type checks
// (still applying range, ignore_friends, blacklist, and fov).
func (f targetFilter) selectTargets(w *World, customKeep func(*Entity) bool) []*Entity {
	var maxDist float32
	if f.rng != nil {
		maxDist = float32(f.rng.Value)
	}
	var bl []string
	if f.blacklist != nil {
		bl = parseTargetBlacklist(f.blacklist.Value)
	}
	var out []*Entity
	for _, e := range w.Entities {
		if e.RuntimeID == w.Self.RuntimeID {
			continue
		}
		if maxDist > 0 && w.DistanceToBox(e) > maxDist {
			continue
		}
		if customKeep != nil {
			if !customKeep(e) {
				continue
			}
		} else if !f.match(e) {
			continue
		}
		if !f.allowWorld(w, e, bl) {
			continue
		}
		out = append(out, e)
	}
	f.sortTargets(w, out)
	return out
}

// sortTargets orders entities according to f.priority.
func (f targetFilter) sortTargets(w *World, targets []*Entity) {
	prio := targetPrioClosest
	if f.priority != nil {
		prio = f.priority.Value
	}
	sort.Slice(targets, func(i, j int) bool {
		a, b := targets[i], targets[j]
		da, db := w.DistanceToBox(a), w.DistanceToBox(b)
		switch prio {
		case targetPrioLowestHealth:
			ha, hb := a.Health, b.Health
			aKnown, bKnown := ha > 0, hb > 0
			if aKnown != bKnown {
				return aKnown
			}
			if aKnown && ha != hb {
				return ha < hb
			}
		case targetPrioCrosshair:
			aa, ab := targetAngle(w, a), targetAngle(w, b)
			if math.Abs(aa-ab) > 1e-4 {
				return aa < ab
			}
		}
		if da != db {
			return da < db
		}
		return a.RuntimeID < b.RuntimeID
	})
}

// pruneDead forgets dead-entity marks for entities that have left the world, so the map
// doesn't grow for the whole session.
func pruneDead(dead map[uint64]bool, w *World) {
	for id := range dead {
		if _, ok := w.Entities[id]; !ok {
			delete(dead, id)
		}
	}
}
