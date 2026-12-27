package hack

import (
	"sync/atomic"

	"mcproxy/internal/clientpack"
)

// GameLookID is the module the proxy reads when a game joins, to pick the pack it hands out.
const GameLookID = "gamelook"

// GameLook changes how the game itself looks through the pack it gets on join. The pack does most of the
// work; while playing, the module keeps the water fog on and says when a rejoin is needed.
type GameLook struct {
	*Base
	hudPanel      *BoolSetting
	panelSpot     *EnumSetting
	panelSize     *EnumSetting
	panelExtras   *BoolSetting
	lowFire       *BoolSetting
	clearWater    *BoolSetting
	clearGlass    *BoolSetting
	noPumpkinBlur *BoolSetting
	noVignette    *BoolSetting
	quietSounds   *BoolSetting
	ghosts        *BoolSetting

	mgr     *Manager
	pack    clientpack.Options        // what the game was given on this join
	told    clientpack.Options        // the choice the player last heard about
	leftOut string                    // why the pack was held back on this join, or ""
	retry   func()                    // allows the pack again after a failed join
	noGhost error                     // why this world cannot have the see-through blocks
	turned  bool                      // switched off since the join
	panel   atomic.Pointer[PanelView] // read by the HUD loop without the manager lock; nil = no panel
	build   panelBuild
}

func init() { Register(func() Module { return NewGameLook() }) }

// NewGameLook returns a disabled GameLook module.
func NewGameLook() *GameLook {
	b := NewBase(GameLookID, "Game Look", CatRender,
		"Changes how your game looks and sounds: an info panel, less in front of your eyes and quieter constant noise. Only you notice it. Leave and rejoin to apply.")
	m := &GameLook{Base: b}
	b.Section("Info panel")
	m.hudPanel = b.Bool("hud_panel", "Show the HUD line as a panel", true)
	m.panelSpot = b.Enum("panel_spot", "Place", clientpack.PanelSpots[0], clientpack.PanelSpots...)
	m.panelSize = b.Enum("panel_size", "Text size", clientpack.PanelSizes[0], clientpack.PanelSizes...)
	m.panelExtras = b.Bool("panel_extras", "Running jobs, low food and worn gear", true)
	b.Section("View")
	m.lowFire = b.Bool("low_fire", "Low fire", true)
	m.clearWater = b.Bool("clear_water", "Clear water", true)
	m.clearGlass = b.Bool("clear_glass", "Clear glass", true)
	m.noPumpkinBlur = b.Bool("no_pumpkin_blur", "No pumpkin blur", true)
	m.noVignette = b.Bool("no_vignette", "No dark edges underground", true)
	b.Section("Sounds")
	m.quietSounds = b.Bool("quiet_sounds", "Quieter rain, portals, furnaces, minecarts and elytra", false)
	b.Section("Building")
	m.ghosts = b.Bool("ghosts", "See-through building preview", false)
	return m
}

func (m *GameLook) setManager(mgr *Manager) { m.mgr = mgr }

func (m *GameLook) options() clientpack.Options {
	o := clientpack.Options{
		HUDPanel:      m.hudPanel.Value,
		LowFire:       m.lowFire.Value,
		ClearWater:    m.clearWater.Value,
		ClearGlass:    m.clearGlass.Value,
		NoPumpkinBlur: m.noPumpkinBlur.Value,
		NoVignette:    m.noVignette.Value,
		QuietSounds:   m.quietSounds.Value,
		Ghosts:        m.ghosts.Value,
	}
	if o.HUDPanel { // where a panel that is not there would sit must not make a new pack
		o.PanelSpot, o.PanelSize = m.panelSpot.Value, m.panelSize.Value
	}
	return o
}

// SavedGameLook returns what the saved settings ask the pack to hold: nothing while Game Look is off.
func SavedGameLook(path string) clientpack.Options {
	if m := savedGameLook(path); m.Enabled() {
		return m.options()
	}
	return clientpack.Options{}
}

// ChosenGameLook returns the saved choices whether Game Look is on or off, for the pack file to download.
func ChosenGameLook(path string) clientpack.Options { return savedGameLook(path).options() }

func savedGameLook(path string) *GameLook {
	if path != "" {
		hacksFileMu.Lock()
		_, byID, _ := loadModulesFromFileLocked(path) // an unreadable file means the defaults: off
		hacksFileMu.Unlock()
		if m, ok := byID[GameLookID].(*GameLook); ok {
			return m
		}
	}
	return NewGameLook()
}

// SetPack tells the module, before the session starts, what the game was given. leftOut says why it got less
// than chosen, or is empty; retry runs when the player turns the module off and on again.
func (m *GameLook) SetPack(pack clientpack.Options, leftOut string, retry func()) {
	m.pack, m.leftOut, m.retry = pack, leftOut, retry
}

// SetNoGhosts tells the module, before the session starts, why the world went without the see-through blocks.
func (m *GameLook) SetNoGhosts(why error) { m.noGhost = why }

func (m *GameLook) OnEnable(ctx Ctx, w *World) error {
	if m.noGhost != nil && m.ghosts.Value {
		if err := ctx.Say("The see-through building preview is not available here: " + m.noGhost.Error() + "."); err != nil {
			return err
		}
	}
	if m.turned {
		m.leftOut = ""
		if m.retry != nil {
			m.retry()
		}
	}
	m.told = m.pack
	return m.OnTick(ctx, w)
}

func (m *GameLook) OnDisable(ctx Ctx, w *World) error {
	m.turned = true
	m.panel.Store(nil)
	w.allowGhosts(false)
	return w.SetFog(ctx, m.ID())
}

func (m *GameLook) OnTick(ctx Ctx, w *World) error {
	want := m.options()
	m.updatePanel(w)
	w.allowGhosts(want.Ghosts && m.pack.Ghosts && m.noGhost == nil)
	if want != m.told {
		m.told = want
		msg := m.leftOut
		if msg == "" && want != m.pack {
			msg = "Game Look: leave and rejoin to apply."
		}
		if msg != "" {
			if err := ctx.Say(msg); err != nil {
				return err
			}
		}
	}
	if want.ClearWater && m.pack.ClearWater {
		return w.SetFog(ctx, m.ID(), clientpack.FogWater)
	}
	return w.SetFog(ctx, m.ID())
}
