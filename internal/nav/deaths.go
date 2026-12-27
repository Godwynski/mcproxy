package nav

import (
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
)

// itemLifetime is how long a dropped item exists: 6000 ticks, counted only while its area is loaded.
// https://minecraft.wiki/w/Item_(entity)#Despawning
const itemLifetime = 5 * time.Minute

// ItemsLeft is the least time the items dropped at this death still have. It is a lower bound: their clock
// stops while the area is unloaded, and the proxy cannot see who else keeps it loaded. After it reaches zero
// the items may be gone. ok is false when there is nothing to fetch: the items were kept, or fell into the void.
func (d DeathLocation) ItemsLeft(now time.Time) (left time.Duration, ok bool) {
	bottom := float32(0)
	if d.Dimension == DimensionOverworld {
		bottom = -64
	}
	if !d.Valid || d.KeptItems || d.Timestamp.IsZero() || d.Y < bottom {
		return 0, false
	}
	return min(itemLifetime, max(0, itemLifetime-now.Sub(d.Timestamp))), true
}

// observeRulesLocked remembers whether this world lets the dead keep their items.
func (t *Tracker) observeRulesLocked(rules []protocol.GameRule) {
	for _, r := range rules {
		if on, ok := r.Value.(bool); ok && strings.EqualFold(r.Name, "keepinventory") {
			t.keepInventory = on
		}
	}
}

// TakeItemNotice returns, once per death and as soon as the player is alive again, the line that says how long
// the dropped items last. It is empty at any other time.
func (t *Tracker) TakeItemNotice(now time.Time) string {
	t.mu.Lock()
	defer t.mu.Unlock()
	if !t.noticeDue {
		return ""
	}
	t.noticeDue = false
	left, ok := t.lastDeath.ItemsLeft(now)
	if !ok || left <= 0 {
		return ""
	}
	d, sec := t.lastDeath, int(left.Seconds())
	return fmt.Sprintf("What you dropped at %d, %d, %d (%s) lasts at least %d:%02d more. The clock stops while nobody is near.",
		int(math.Floor(float64(d.X))), int(math.Floor(float64(d.Y))), int(math.Floor(float64(d.Z))),
		DimensionTag(d.Dimension), sec/60, sec%60)
}
