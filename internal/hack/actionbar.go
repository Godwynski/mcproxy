package hack

import (
	"sync"
	"time"

	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// Actionbar priority tiers so urgent alerts are never overwritten by passive HUD updates.
const (
	ActionbarHUD    = 10 // The coordinates line, shown whenever nothing else is
	ActionbarTask   = 30 // What you are doing now (AutoBuild progress, Elytra flight line)
	ActionbarWarn   = 50 // Warnings and finds (low HP/armour, wall ahead, lava near, ancient debris)
	ActionbarDanger = 80 // Immediate danger (creeper/warden, lava behind the block you mine)
)

type actionbarState struct {
	mu       sync.Mutex
	priority int
	expires  time.Time
}

// ShowActionbar displays an actionbar message if priority is at least as high as the currently
// active message (or the previous message has expired). remainTicks controls Bedrock's display
// duration and also sets the priority hold window.
func (w *World) ShowActionbar(ctx Ctx, priority int, text string, remainTicks, fadeOutTicks int32) error {
	if ctx == nil || w == nil {
		return nil
	}
	now := time.Now()
	hold := time.Duration(max(remainTicks, 20)) * 50 * time.Millisecond
	w.actionbar.mu.Lock()
	if now.Before(w.actionbar.expires) && priority < w.actionbar.priority {
		w.actionbar.mu.Unlock()
		return nil
	}
	w.actionbar.priority = priority
	w.actionbar.expires = now.Add(hold)
	w.actionbar.mu.Unlock()

	return ctx.SendToClient(&packet.SetTitle{
		ActionType:      packet.TitleActionSetActionBar,
		Text:            GameText(text),
		FadeInDuration:  0,
		RemainDuration:  remainTicks,
		FadeOutDuration: fadeOutTicks,
	})
}

// ReleaseActionbar gives the line up, unless a more important message holds it. The game fades the old text
// within 3 seconds by itself: no packet removes it sooner, and a title "clear" only wipes the server's titles.
func (w *World) ReleaseActionbar(priority int) {
	if w == nil {
		return
	}
	w.actionbar.mu.Lock()
	defer w.actionbar.mu.Unlock()
	if time.Now().Before(w.actionbar.expires) && priority < w.actionbar.priority {
		return
	}
	w.actionbar.priority = 0
	w.actionbar.expires = time.Time{}
}

// ActionbarBusy reports whether a message with priority strictly greater than minPriority is
// currently active on the actionbar.
func (w *World) ActionbarBusy(minPriority int) bool {
	if w == nil {
		return false
	}
	w.actionbar.mu.Lock()
	defer w.actionbar.mu.Unlock()
	return time.Now().Before(w.actionbar.expires) && w.actionbar.priority > minPriority
}
