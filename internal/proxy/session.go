package proxy

import (
	"fmt"
	"log/slog"
	"math"
	"mcproxy/internal/keybind"
	"sort"
	"strings"
	"sync"
	"time"

	"mcproxy/internal/config"
	"mcproxy/internal/hack"
	"mcproxy/internal/nav"
	"mcproxy/internal/worldmap"
	"mcproxy/internal/xray"

	"github.com/sandertv/gophertunnel/minecraft"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// session is one player's relay: both directions plus the state they share.
type session struct {
	client, server *minecraft.Conn
	feed           *feed  // shared with the Proxy; nil in tests that build sessions directly
	cmdVersion     string // CommandRequest.Version last sent by the client
	log            *slog.Logger
	target         Target
	hashed         bool   // server uses block network ID hashes, which X-ray needs
	entityID       uint64 // player's EntityRuntimeID from StartGame
	privateAllowed bool
	privateReason  string

	mu                 sync.Mutex // serialises server-to-client writes with local mods, visuals, and form state
	xray               bool
	xrayStyle          string // xray.StyleBoth, xray.StyleOutline, xray.StyleGlass
	xrayAutoNV         bool
	xrayFilter         *xray.Filter
	outlines           *xray.OutlineTracker
	lastOutlinePos     [3]float32
	hasOutlinePos      bool
	lastOutlineSync    time.Time
	outlinesDirty      bool
	warned             bool
	chunks             *xray.ChunkCache
	worldMap           *worldmap.WorldMap
	visuals            *xray.Visuals
	nav                *nav.Tracker
	entities           *nav.EntityIndex
	profiles           *config.ProfileStore
	waypoints          *nav.WaypointStore
	lastPersistedDeath time.Time
	selectedWP         *nav.Waypoint
	beacons            *beaconTracker
	beaconsEnabled     bool
	lastBeaconPos      [3]float32
	hasBeaconPos       bool
	lastBeaconSync     time.Time
	cutArmed           bool
	cutDelay           time.Duration
	cutIdle            time.Duration // .cut idle: abort once item moves stop for this long; 0 = off
	cutIdleGen         uint64        // bumps on every move/disarm so stale idle timers do nothing
	cutTriggered       bool
	cutMessage         string
	heldSlot           int
	hotbar             [9]protocol.ItemInstance
	hudEnabled         bool
	hudStop            chan struct{}
	favorites          []string
	mods               modMenuState
	hacks              *hack.Manager           // Wurst-style cheat modules; nil when private modules are disabled
	subReqs            uint64                  // SubChunkRequests seen from the client (diagnostics)
	subAnswered        uint64                  // ...of which answered from the cache
	reconnect          func(xrayOn bool) error // reconnects the client to the proxy, carrying X-ray state
	expandAlias        func(string) string
	sneakAction        func() string // double-tap-sneak bind; nil or "" = off
	sneakTap           keybind.SneakDoubleTap
	lastSneakMode      uint32                  // last InputMode seen by observeSneakGesture
	sawRawSneak        bool                    // client sends Bedrock 1.21.40+/1.26 Sneak*Raw flags
	sawToggleSneak     bool                    // client sends InputFlagSneakToggleDown
	gestureRun         func(line string) error // test hook; nil = s.command
	onClientPacket     func(packet.Packet)     // optional test hook invoked in clientToServer
	startedAt          time.Time
	autoBuildScope     string
}

// upstreamError tags errors originating from writes to the upstream server inside clientToServer.
type upstreamError struct{ err error }

func (e upstreamError) Error() string { return e.err.Error() }
func (e upstreamError) Unwrap() error { return e.err }

// clientError tags errors originating from writes to the client inside serverToClient.
type clientError struct{ err error }

func (e clientError) Error() string { return e.err.Error() }
func (e clientError) Unwrap() error { return e.err }

// hackCtx lets hack modules inject packets. Conn writes are goroutine-safe, so these never take s.mu.
type hackCtx struct{ s *session }

func (c hackCtx) SendToServer(pk packet.Packet) error { return c.s.server.WritePacket(pk) }
func (c hackCtx) SendToClient(pk packet.Packet) error { return c.s.client.WritePacket(pk) }
func (c hackCtx) Say(msg string) error {
	if c.s.log != nil {
		c.s.log.Debug("hack say", "msg", msg)
	}
	c.s.feed.add(msg)
	return c.s.client.WritePacket(&packet.Text{TextType: packet.TextTypeRaw, Message: "§b[hacks]§r " + msg})
}

func (s *session) clientToServer() error {
	for {
		pk, err := s.client.ReadPacket()
		if err != nil {
			return err
		}
		if s.onClientPacket != nil {
			s.onClientPacket(pk)
		}
		now := time.Now()
		if s.nav != nil {
			s.nav.ObserveClientPacket(pk, now)
		}
		switch p := pk.(type) {
		case *packet.ResourcePackClientResponse:
			// Each connection completes its own resource pack negotiation.
			continue
		case *packet.ServerBoundLoadingScreen:
			if _, hasID := p.LoadingScreenID.Value(); !hasID {
				// The upstream dialer already sends the initial loading handshake.
				continue
			}
		case *packet.ModalFormResponse:
			if s.hacks != nil && s.hacks.OwnsForm(p.FormID) {
				if err := s.hacks.HandleForm(p); err != nil {
					return err
				}
				continue
			}
			if err := s.formResponse(p); err != nil {
				return err
			}
			continue
		case *packet.SubChunkRequest:
			s.mu.Lock()
			var f *xray.Filter
			if s.xray && s.usesGlassLocked() {
				f = s.currentFilter()
			}
			var resp *packet.SubChunk
			var answered bool
			if s.hashed && s.chunks != nil {
				resp, answered = s.chunks.AnswerSubChunkRequest(p, f)
			}
			s.subReqs++
			if answered {
				s.subAnswered++
			}
			var writeErr error
			if answered {
				writeErr = s.client.WritePacket(resp)
			}
			s.mu.Unlock()
			if answered {
				if writeErr != nil {
					return writeErr
				}
				continue
			}
		case *packet.CommandRequest:
			s.mu.Lock()
			s.cmdVersion = p.Version // reused for slash commands sent from the web UI
			s.mu.Unlock()
			if s.log != nil {
				s.log.Debug("client command", "version", p.Version, "origin", p.CommandOrigin.Origin,
					"uid", p.CommandOrigin.PlayerUniqueID, "internal", p.Internal)
			}
		case *packet.MobEquipment:
			s.mu.Lock()
			s.observeInventoryLocked(pk, true)
			s.mu.Unlock()
		case *packet.PlayerAuthInput, *packet.MovePlayer:
			if pai, ok := pk.(*packet.PlayerAuthInput); ok {
				s.observeSneakGesture(pai)
			}
			s.mu.Lock()
			var syncErr error
			if s.nav != nil {
				snap := s.nav.Snapshot()
				if s.xray && s.usesOutlinesLocked() && now.Sub(s.lastOutlineSync) >= 250*time.Millisecond {
					if snap.HasPosition && (!s.hasOutlinePos || xray.MovedEnough(snap.X, snap.Y, snap.Z, s.lastOutlinePos[0], s.lastOutlinePos[1], s.lastOutlinePos[2], 1.5)) {
						syncErr = s.syncOutlinesLocked(false)
					}
				}
				if syncErr == nil && s.beaconsEnabled && s.privateAllowed && snap.HasPosition {
					if !s.hasBeaconPos || beaconNeedsMoveSync(snap.X, snap.Y, snap.Z, s.lastBeaconPos[0], s.lastBeaconPos[1], s.lastBeaconPos[2]) {
						syncErr = s.syncBeaconsLocked()
					}
				}
			}
			s.mu.Unlock()
			if syncErr != nil {
				return syncErr
			}
		}
		if t, ok := pk.(*packet.Text); ok && strings.HasPrefix(strings.TrimSpace(t.Message), ".") {
			if err := s.command(t.Message); err != nil {
				return err
			}
			continue // local dot-commands never reach the server; normal chat and /commands pass through
		}
		s.restoreClickedBlock(pk)
		if s.hacks != nil {
			var drop bool
			if pk, drop = s.hacks.HandleClient(pk); drop {
				continue
			}
		}
		if err := s.server.WritePacket(pk); err != nil {
			return upstreamError{err: err}
		}
		if err := s.maybeTriggerCut(pk); err != nil {
			return err
		}
	}
}

// restoreClickedBlock puts the real block ID back into block clicks made while glass X-ray
// shows that block as glass. The server checks the clicked block against its own world and
// refuses to place anything when they differ.
func (s *session) restoreClickedBlock(pk packet.Packet) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.xray || !s.usesGlassLocked() || s.chunks == nil {
		return
	}
	f := s.currentFilter()
	fix := func(d *protocol.UseItemTransactionData) {
		if d.ActionType != protocol.UseItemActionClickBlock {
			return
		}
		p := d.BlockPosition
		d.BlockRuntimeID = s.chunks.RealClickedBlock(f, p.X(), p.Y(), p.Z(), d.BlockRuntimeID)
	}
	switch p := pk.(type) {
	case *packet.InventoryTransaction:
		if d, ok := p.TransactionData.(*protocol.UseItemTransactionData); ok {
			fix(d)
		}
	case *packet.PlayerAuthInput:
		if d, ok := p.ItemInteractionData.Value(); ok {
			fix(&d)
			p.ItemInteractionData = protocol.Option(d)
		}
	}
}

func (s *session) serverToClient() error {
	for {
		pk, err := s.server.ReadPacket()
		if err != nil {
			return err
		}
		now := time.Now()
		s.mu.Lock()
		if s.nav != nil {
			s.nav.ObserveServerPacket(pk, now)
			if d := s.nav.LastDeath(); d.Valid && !d.Timestamp.Equal(s.lastPersistedDeath) {
				s.lastPersistedDeath = d.Timestamp
				if s.waypoints != nil && s.target.ID != "" {
					_ = s.waypoints.SetLastDeath(s.target.ID, d)
				}
				if s.log != nil {
					s.log.Info("recorded death",
						"x", int(math.Floor(float64(d.X))),
						"y", int(math.Floor(float64(d.Y))),
						"z", int(math.Floor(float64(d.Z))),
						"dim", nav.DimensionTag(d.Dimension))
				}
			}
		}
		if s.entities != nil {
			s.entities.ObserveServerPacket(pk, now)
		}
		s.observeInventoryLocked(pk, false)
		s.track(pk)
		pk, drop := s.clientView(pk)
		if !drop && s.hacks != nil {
			pk, drop = s.hacks.HandleServer(pk)
		}
		if drop {
			s.mu.Unlock()
			continue
		}
		outPk := pk
		if s.xray && s.usesGlassLocked() {
			outPk = s.filter(pk)
		}
		err = s.client.WritePacket(outPk)
		if err == nil && s.xray && s.usesOutlinesLocked() {
			switch pk.(type) {
			case *packet.ChangeDimension:
				err = s.clearOutlinesLocked()
				s.outlinesDirty = true
			case *packet.UpdateBlock, *packet.UpdateSubChunkBlocks:
				err = s.syncOutlinesLocked(true)
			case *packet.LevelChunk, *packet.SubChunk:
				s.outlinesDirty = true
				if now.Sub(s.lastOutlineSync) >= 350*time.Millisecond {
					err = s.syncOutlinesLocked(false)
				}
			}
		}
		if err == nil && s.beaconsEnabled {
			switch pk.(type) {
			case *packet.ChangeDimension:
				err = s.clearBeaconsLocked()
			case *packet.DeathInfo, *packet.UpdateAttributes:
				if s.privateAllowed && s.nav != nil && s.nav.LastDeath().Valid {
					err = s.syncBeaconsLocked()
				}
			}
		}
		s.mu.Unlock()
		if err != nil {
			return clientError{err: err}
		}
	}
}

func (s *session) runHUDLoop() {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-s.hudStop:
			return
		case <-ticker.C:
			s.mu.Lock()
			var err error
			if s.xray && s.usesOutlinesLocked() && s.outlinesDirty && s.client != nil {
				err = s.syncOutlinesLocked(false)
			}
			if err == nil && s.beaconsEnabled && s.privateAllowed && s.client != nil && time.Since(s.lastBeaconSync) >= beaconMinInterval {
				err = s.syncBeaconsLocked()
			}
			if err == nil && s.hudEnabled && s.privateAllowed && s.client != nil {
				text := s.formatHUDLocked()
				err = s.client.WritePacket(&packet.SetTitle{
					ActionType: packet.TitleActionSetActionBar,
					Text:       text,
				})
			}
			s.mu.Unlock()
			if err != nil {
				return
			}
		}
	}
}

func (s *session) formatHUDLocked() string {
	if s.nav == nil {
		return ""
	}
	lat, hasLat := s.measuredLatency()
	text := s.nav.FormatHUD(s.selectedWP, lat, hasLat)
	if s.xray {
		text += " | §a● XRay§r"
	}
	if s.entities != nil {
		snap := s.nav.Snapshot()
		if snap.HasPosition {
			count, nearest := s.entities.NearbyHostiles(snap.X, snap.Y, snap.Z, 24)
			if count > 0 && nearest != nil {
				text += fmt.Sprintf(" | Hostiles:%d (%.0fm)", count, nearest.Distance)
			}
		}
	}
	return text
}

func (s *session) measuredLatency() (time.Duration, bool) {
	if s.server == nil {
		return 0, false
	}
	lat := s.server.Latency()
	if lat <= 0 {
		return 0, false
	}
	return lat, true
}

func (s *session) command(msg string) error {
	trimmed := strings.TrimSpace(msg)
	if s.expandAlias != nil {
		trimmed = s.expandAlias(trimmed)
	}
	fields := strings.Fields(trimmed)
	if len(fields) == 0 {
		return nil
	}
	cmd := strings.ToLower(fields[0])
	args := fields[1:]

	if s.hacks != nil {
		if handled, err := s.hacks.Command(trimmed); handled {
			return err
		}
	}
	switch cmd {
	case ".mods":
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.openModsLocked(8)
	case ".panic":
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.panicLocked()
	case ".xray":
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.handleXrayCommandLocked(args)
	case ".hud":
		s.mu.Lock()
		defer s.mu.Unlock()
		if !s.privateAllowed {
			return s.say("Private modules disabled: " + s.privateReason)
		}
		return s.setHUDLocked(!s.hudEnabled)
	case ".daylight":
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.handleDaylightCommandLocked(args)
	case ".weather":
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.handleWeatherCommandLocked(args)
	case ".nightvision", ".nv":
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.handleNightVisionCommandLocked(args)
	case ".coords", ".coordinates":
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.handleCoordsCommandLocked(args)
	case ".profile":
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.handleProfileCommandLocked(args)
	case ".pos":
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.reportPositionLocked()
	case ".ping":
		lat, ok := s.measuredLatency()
		if !ok {
			return s.say("Measured upstream latency: n/a")
		}
		return s.say(fmt.Sprintf("Measured upstream latency: %dms", lat.Milliseconds()))
	case ".xstats":
		s.mu.Lock()
		defer s.mu.Unlock()
		st := s.chunks.Stats()
		return s.say(fmt.Sprintf("cols=%d subs=%d redraws=%d parsefail=%d subreq=%d answered=%d hashed=%v xray=%v style=%s",
			st.Current, st.SubChunks, st.Redraws, st.ParseFailures, s.subReqs, s.subAnswered, s.hashed, s.xray, s.currentXrayStyleLocked()))
	case ".death":
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.reportLastDeathLocked()
	case ".wp", ".waypoint":
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.handleWaypointCommandLocked(args)
	case ".cut":
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.handleCutCommandLocked(args)
	case ".dropcut":
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.handleDropCutCommandLocked()
	case ".help":
		if s.hacks != nil {
			if err := s.say("Hacks: " + hack.CommandHelp); err != nil {
				return err
			}
		}
		return s.say("Commands: .mods, .xray [on|off|outline|storage|search <block>|all|overworld|nether], .panic, .hud, .pos, .ping, .death, .wp <add|list|del|select|beacons>, .cut [0-5000|now|idle [1-60]|off], .dropcut")
	default:
		return s.say("Commands: .xray, .mods, .panic, .hud, .pos, .ping, .death, .wp, .cut, .dropcut, .help")
	}
}

func (s *session) currentXrayStyleLocked() string {
	style, ok := xray.NormalizeStyle(s.xrayStyle)
	if !ok {
		return xray.StyleOutline
	}
	return style
}

func (s *session) usesGlassLocked() bool {
	return xray.StyleUsesGlass(s.currentXrayStyleLocked())
}

func (s *session) usesOutlinesLocked() bool {
	return xray.StyleUsesOutlines(s.currentXrayStyleLocked())
}

func (s *session) handleXrayCommandLocked(args []string) error {
	if !s.privateAllowed {
		return s.say("Private modules disabled: " + s.privateReason)
	}
	if len(args) == 0 {
		return s.toggleXrayLocked()
	}
	sub := strings.ToLower(args[0])
	switch sub {
	case "on":
		if s.xray {
			return s.say("X-ray is already §aON§r (" + presetLabel(s.currentFilter().Config().Preset) + ").")
		}
		return s.toggleXrayLocked()
	case "off":
		if !s.xray {
			return s.say("X-ray is already §cOFF§r.")
		}
		return s.toggleXrayLocked()
	case xray.PresetAll, xray.PresetOverworld, xray.PresetNether:
		return s.setXrayPresetLocked(sub)
	case xray.StyleBoth, xray.StyleGlass, "walls", "through", "allblocks", "terrain", "natural":
		return s.say("Glass X-ray was removed. X-ray now always uses frames: §e.xray outline§r (ores + storage) or §e.xray storage§r.")
	case xray.StyleOutline, "esp", "box", "boxes", "wireframe":
		norm, _ := xray.NormalizeStyle(sub)
		if s.currentFilter().SearchBlock() != "" {
			if f, err := xray.NewFilter(xray.Config{Preset: xray.PresetAll, ThroughWalls: s.currentFilter().Config().ThroughWalls}); err == nil {
				s.xrayFilter = f
			}
		}
		if err := s.setXrayStyleLocked(norm); err != nil {
			return err
		}
		// Picking a style is a request to see it, so switch X-ray on if it was off.
		if !s.xray && s.hashed {
			return s.toggleXrayLocked()
		}
		return nil
	case "search":
		if !s.hashed {
			return s.say("X-ray needs a server using block network ID hashes (BDS: block-network-ids-are-hashes=true).")
		}
		if len(args) < 2 {
			f, err := xray.NewFilter(xray.Config{Preset: xray.PresetAll, ThroughWalls: s.currentFilter().Config().ThroughWalls})
			if err != nil {
				return s.say("Could not reset X-ray search: " + err.Error())
			}
			s.xrayFilter = f
			if s.xray && s.usesOutlinesLocked() {
				if err := s.syncOutlinesLocked(true); err != nil {
					return err
				}
			}
			return s.say("X-ray search cleared (normal outlines).")
		}
		query := strings.Join(args[1:], "_")
		f, err := xray.NewFilter(xray.Config{
			Preset:       xray.PresetCustom,
			ThroughWalls: s.currentFilter().Config().ThroughWalls,
			SearchBlock:  query,
		})
		if err != nil {
			return s.say("Could not set X-ray search: " + err.Error())
		}
		s.xrayFilter = f
		s.xrayStyle = xray.StyleOutline
		if s.xray {
			if err := s.syncOutlinesLocked(true); err != nil {
				return err
			}
		} else {
			if err := s.toggleXrayLocked(); err != nil {
				return err
			}
		}
		return s.say("X-ray search: framing §e" + f.SearchBlock() + "§r only. §e.xray search§r or §e.xray outline§r returns to normal.")
	case "storage", "containers", "chests":
		// Storage ESP: outline frames on chests, barrels, shulkers and spawners only, no ores.
		if !s.hashed {
			return s.say("X-ray needs a server using block network ID hashes (BDS: block-network-ids-are-hashes=true).")
		}
		if err := s.setXrayStyleLocked(xray.StyleOutline); err != nil {
			return err
		}
		if err := s.setXrayPresetLocked(xray.PresetCustom); err != nil {
			return err
		}
		if !s.xray {
			if err := s.toggleXrayLocked(); err != nil {
				return err
			}
		}
		return s.say("Storage ESP: chests, barrels, shulkers, ender chests and spawners only. §e.xray all§r brings ores back.")
	default:
		return s.say("Usage: .xray [on|off|outline|storage|search <block>|all|overworld|nether]")
	}
}

func (s *session) setXrayPresetLocked(preset string) error {
	if !s.hashed {
		return s.say("X-ray needs a server using block network ID hashes (BDS: block-network-ids-are-hashes=true).")
	}
	throughWalls := s.currentFilter().Config().ThroughWalls
	f, err := xray.NewFilter(xray.Config{Preset: preset, ThroughWalls: throughWalls})
	if err != nil {
		return s.say("Invalid X-ray preset: " + err.Error())
	}
	s.xrayFilter = f
	if s.xray {
		if s.usesGlassLocked() {
			if err := s.redrawChunksLocked(); err != nil {
				return err
			}
		}
		if s.usesOutlinesLocked() {
			if err := s.syncOutlinesLocked(true); err != nil {
				return err
			}
		}
		return s.say("X-ray preset set to §e" + presetLabel(preset) + "§r (active).")
	}
	return s.say("X-ray preset set to §e" + presetLabel(preset) + "§r.")
}

func (s *session) setXrayStyleLocked(style string) error {
	if !s.hashed {
		return s.say("X-ray needs a server using block network ID hashes (BDS: block-network-ids-are-hashes=true).")
	}
	norm, ok := xray.NormalizeStyle(style)
	if !ok {
		return s.say("Usage: .xray [outline|both|glass]")
	}
	prevGlass := s.usesGlassLocked()
	s.xrayStyle = norm
	nextGlass := s.usesGlassLocked()
	nextOutlines := s.usesOutlinesLocked()

	if s.xray {
		if nextGlass != prevGlass {
			if err := s.redrawChunksLocked(); err != nil {
				return err
			}
			if nextGlass {
				if err := s.enableAutoNightVisionLocked(); err != nil {
					return err
				}
			} else {
				if err := s.disableAutoNightVisionLocked(); err != nil {
					return err
				}
			}
		}
		if nextOutlines {
			if err := s.syncOutlinesLocked(true); err != nil {
				return err
			}
		} else {
			if err := s.clearOutlinesLocked(); err != nil {
				return err
			}
		}
	}
	return s.say("X-ray style set to §e" + xrayStyleLabel(norm) + "§r.")
}

func (s *session) setXrayThroughWallsLocked(throughWalls bool) error {
	if !s.hashed {
		return s.say("X-ray needs a server using block network ID hashes (BDS: block-network-ids-are-hashes=true).")
	}
	cur := s.currentFilter().Config()
	f, err := xray.NewFilter(xray.Config{
		Preset:       cur.Preset,
		SelectedOres: cur.SelectedOres,
		ThroughWalls: throughWalls,
	})
	if err != nil {
		return s.say("Could not update X-ray mode: " + err.Error())
	}
	s.xrayFilter = f
	if s.xray && s.usesGlassLocked() {
		if err := s.redrawChunksLocked(); err != nil {
			return err
		}
	}
	if throughWalls {
		return s.say("X-ray mode set to §eThrough Walls§r (ores & chests visible through all blocks).")
	}
	return s.say("X-ray mode set to §eTerrain Only§r (natural stone/dirt hidden).")
}

func (s *session) toggleXrayLocked() error {
	if !s.privateAllowed {
		return s.say("Private modules disabled: " + s.privateReason)
	}
	if !s.hashed {
		return s.say("X-ray needs a server using block network ID hashes (BDS: block-network-ids-are-hashes=true).")
	}
	s.xray = !s.xray
	if s.xray {
		if s.usesGlassLocked() {
			if err := s.redrawChunksLocked(); err != nil {
				return err
			}
			if err := s.enableAutoNightVisionLocked(); err != nil {
				return err
			}
		}
		if s.usesOutlinesLocked() {
			if err := s.syncOutlinesLocked(true); err != nil {
				return err
			}
		}
		return s.say(presetLabel(s.currentFilter().Config().Preset) + " · " + xrayStyleLabel(s.currentXrayStyleLocked()) + " · X-ray §aON")
	}
	if s.usesGlassLocked() {
		if err := s.redrawChunksLocked(); err != nil {
			return err
		}
	}
	if err := s.clearOutlinesLocked(); err != nil {
		return err
	}
	if err := s.disableAutoNightVisionLocked(); err != nil {
		return err
	}
	return s.say("X-ray §cOFF")
}

func (s *session) enableAutoNightVisionLocked() error {
	if s.visuals == nil || s.visuals.NightVision() {
		return nil
	}
	s.xrayAutoNV = true
	for _, pk := range s.visuals.SetNightVision(true, s.entityID) {
		if err := s.client.WritePacket(pk); err != nil {
			return err
		}
	}
	return nil
}

func (s *session) disableAutoNightVisionLocked() error {
	if !s.xrayAutoNV {
		return nil
	}
	s.xrayAutoNV = false
	if s.visuals == nil {
		return nil
	}
	for _, pk := range s.visuals.SetNightVision(false, s.entityID) {
		if err := s.client.WritePacket(pk); err != nil {
			return err
		}
	}
	return nil
}

func (s *session) syncOutlinesLocked(force bool) error {
	if s.chunks == nil || s.client == nil {
		return nil
	}
	if s.outlines == nil {
		s.outlines = xray.NewOutlineTracker()
	}
	var dim int32
	var px, py, pz, eyeY float32
	if s.nav != nil {
		snap := s.nav.Snapshot()
		dim = snap.Dimension
		px, py, pz = snap.X, snap.Y, snap.Z
		eyeY = snap.Y + nav.PlayerEyeHeight
	}
	pks := s.outlines.Sync(s.chunks, s.currentFilter(), dim, px, eyeY, pz)
	s.lastOutlinePos = [3]float32{px, py, pz}
	s.hasOutlinePos = true
	s.lastOutlineSync = time.Now()
	s.outlinesDirty = false
	_ = force
	for _, pk := range pks {
		if err := s.client.WritePacket(pk); err != nil {
			return err
		}
	}
	return nil
}

func (s *session) clearOutlinesLocked() error {
	s.outlinesDirty = false
	s.hasOutlinePos = false
	if s.outlines == nil || s.client == nil {
		return nil
	}
	for _, pk := range s.outlines.Clear() {
		if err := s.client.WritePacket(pk); err != nil {
			return err
		}
	}
	return nil
}

// redrawChunksLocked makes the client show chunks through the current X-ray glass state.
//
// Bedrock keeps every sub-chunk it already loaded: re-sent columns, unsolicited sub-chunks, a
// moved chunk publisher and a local dimension round trip all leave them in place (verified on
// 1.26.66). Filtering only works on chunks the client loads fresh, so the proxy reconnects the
// client to itself and hands the X-ray state to the new session. Caller holds mu.
func (s *session) redrawChunksLocked() error {
	if s.reconnect == nil {
		return nil
	}
	if err := s.say("Reconnecting to apply X-ray to the terrain (about 20s)…"); err != nil {
		return err
	}
	return s.reconnect(s.xray)
}

func (s *session) setHUDLocked(enabled bool) error {
	s.hudEnabled = enabled
	if !enabled {
		if err := s.client.WritePacket(&packet.SetTitle{ActionType: packet.TitleActionClear}); err != nil {
			return err
		}
		return s.say("Actionbar HUD §cOFF")
	}
	if text := s.formatHUDLocked(); text != "" {
		if err := s.client.WritePacket(&packet.SetTitle{ActionType: packet.TitleActionSetActionBar, Text: text}); err != nil {
			return err
		}
	}
	return s.say("Actionbar HUD §aON")
}

// panicLocked immediately restores all local proxy display/HUD overrides without
// disturbing any pending upstream server forms. Add-on gameplay abilities have
// their own server-side Reset Abilities action (/example:reset).
func (s *session) panicLocked() error {
	// Hacks go off first, so a failed write further down can't leave them on (and saved on).
	if s.hacks != nil {
		s.hacks.Panic()
	}
	if s.xray {
		wasGlass := s.usesGlassLocked()
		s.xray = false
		if wasGlass {
			if err := s.redrawChunksLocked(); err != nil {
				return err
			}
		}
	}
	if err := s.clearOutlinesLocked(); err != nil {
		return err
	}
	if err := s.clearBeaconsLocked(); err != nil {
		return err
	}
	s.cutArmed = false
	s.cutDelay = 0
	s.disarmIdleCutLocked()
	s.xrayAutoNV = false
	if s.mods.coordinates != nil {
		if err := s.setCoordinatesLocked(nil); err != nil {
			return err
		}
	}
	if s.visuals != nil {
		for _, pk := range s.visuals.ResetAll(s.entityID) {
			if err := s.client.WritePacket(pk); err != nil {
				return err
			}
		}
	}
	if s.hudEnabled {
		s.hudEnabled = false
		if err := s.client.WritePacket(&packet.SetTitle{ActionType: packet.TitleActionClear}); err != nil {
			return err
		}
	}
	s.selectedWP = nil
	// Clear any pending local mod menu actions, leaving m.upstreamForms completely intact.
	s.mods.menuActions = nil
	s.mods.activeMenu = nil
	return s.say("Panic: local proxy overrides restored. For Survival add-on abilities, run /example:reset.")
}

func (s *session) reportPositionLocked() error {
	if s.nav == nil {
		return s.say("Position unavailable.")
	}
	snap := s.nav.Snapshot()
	if !snap.HasPosition {
		return s.say("Position unavailable yet.")
	}
	msg := fmt.Sprintf("Pos: %d, %d, %d (%s · %s)",
		int(math.Floor(float64(snap.X))),
		int(math.Floor(float64(snap.Y))),
		int(math.Floor(float64(snap.Z))),
		nav.DimensionTag(snap.Dimension),
		snap.Heading,
	)
	if cx, cz, targetDim, ok := nav.ConvertCoords(snap.X, snap.Z, snap.Dimension); ok {
		msg += fmt.Sprintf(" · %s: %d, %d", nav.DimensionTag(targetDim), cx, cz)
	}
	if snap.LastDeath.Valid {
		msg += fmt.Sprintf(" · Last death: %d, %d, %d (%s)",
			int(math.Floor(float64(snap.LastDeath.X))),
			int(math.Floor(float64(snap.LastDeath.Y))),
			int(math.Floor(float64(snap.LastDeath.Z))),
			nav.DimensionTag(snap.LastDeath.Dimension),
		)
	}
	return s.say(msg)
}

func (s *session) reportLastDeathLocked() error {
	var d nav.DeathLocation
	if s.nav != nil {
		d = s.nav.LastDeath()
	}
	if !d.Valid && s.waypoints != nil && s.target.ID != "" {
		d = s.waypoints.LastDeath(s.target.ID)
	}
	if !d.Valid {
		return s.say("No death recorded yet for this world.")
	}
	return s.say(fmt.Sprintf("Last death: %d, %d, %d (%s)",
		int(math.Floor(float64(d.X))),
		int(math.Floor(float64(d.Y))),
		int(math.Floor(float64(d.Z))),
		nav.DimensionTag(d.Dimension),
	))
}

func (s *session) handleWaypointCommandLocked(args []string) error {
	if !s.privateAllowed {
		return s.say("Private modules disabled: " + s.privateReason)
	}
	if len(args) == 0 {
		return s.say("Usage: .wp add <name> | .wp list | .wp del <name> | .wp select <name|off> | .wp beacons [on|off]")
	}
	if strings.EqualFold(args[0], "beacons") {
		return s.handleWaypointBeaconsLocked(args[1:])
	}
	if s.waypoints == nil || s.target.ID == "" {
		return s.say("Waypoints are unavailable for this target.")
	}
	if handled, err := s.handleWaypointExtraLocked(args); handled {
		return err
	}
	switch strings.ToLower(args[0]) {
	case "add":
		if len(args) < 2 {
			return s.say("Usage: .wp add <name>")
		}
		if s.nav == nil || !s.nav.Snapshot().HasPosition {
			return s.say("Position unavailable yet.")
		}
		snap := s.nav.Snapshot()
		name := strings.Join(args[1:], " ")
		wp, err := s.waypoints.Add(s.target.ID, name, snap.X, snap.Y, snap.Z, snap.Dimension)
		if err != nil {
			return s.say("Could not save waypoint: " + err.Error())
		}
		if err := s.syncBeaconsLocked(); err != nil {
			return err
		}
		return s.say(fmt.Sprintf("Saved waypoint %q at %d, %d, %d (%s).",
			wp.Name, int(math.Floor(float64(wp.X))), int(math.Floor(float64(wp.Y))), int(math.Floor(float64(wp.Z))), nav.DimensionTag(wp.Dimension)))
	case "list":
		all := len(args) > 1 && strings.EqualFold(args[1], "all")
		wps, elsewhere := s.waypointsHereLocked()
		if len(wps)+len(elsewhere) == 0 {
			return s.say("No waypoints saved for this world.")
		}
		rest := ""
		if all {
			wps = append(wps, elsewhere...)
		} else if len(elsewhere) > 0 {
			rest = fmt.Sprintf("%d in other dimensions: .wp list all", len(elsewhere))
		}
		if len(wps) == 0 {
			return s.say("No waypoints in this dimension. " + rest)
		}
		if rest != "" {
			rest = " §7(" + rest + ")"
		}
		parts := make([]string, 0, len(wps))
		for _, wp := range wps {
			parts = append(parts, fmt.Sprintf("%s (%d,%d,%d %s)", wp.Name, int(math.Floor(float64(wp.X))), int(math.Floor(float64(wp.Y))), int(math.Floor(float64(wp.Z))), nav.DimensionTag(wp.Dimension)))
		}
		return s.say("Waypoints: " + strings.Join(parts, "; ") + rest)
	case "del", "rm", "remove":
		if len(args) < 2 {
			return s.say("Usage: .wp del <name>")
		}
		name := strings.Join(args[1:], " ")
		removed, err := s.waypoints.Remove(s.target.ID, name)
		if err != nil {
			return s.say("Could not remove waypoint: " + err.Error())
		}
		if !removed {
			return s.say(fmt.Sprintf("Waypoint %q not found.", name))
		}
		if s.selectedWP != nil && strings.EqualFold(s.selectedWP.Name, name) {
			s.selectedWP = nil
		}
		if err := s.syncBeaconsLocked(); err != nil {
			return err
		}
		return s.say(fmt.Sprintf("Removed waypoint %q.", name))
	case "select":
		if len(args) < 2 {
			return s.say("Usage: .wp select <name|off>")
		}
		name := strings.Join(args[1:], " ")
		if strings.EqualFold(name, "off") || strings.EqualFold(name, "none") {
			s.selectedWP = nil
			if err := s.syncBeaconsLocked(); err != nil {
				return err
			}
			return s.say("Cleared active waypoint.")
		}
		wp, ok := s.waypoints.Find(s.target.ID, name)
		if !ok {
			return s.say(fmt.Sprintf("Waypoint %q not found.", name))
		}
		s.selectedWP = &wp
		if err := s.syncBeaconsLocked(); err != nil {
			return err
		}
		return s.say(fmt.Sprintf("Selected waypoint %q (%s).", wp.Name, nav.DimensionTag(wp.Dimension)))
	default:
		return s.say("Usage: .wp add <name> | .wp list | .wp del <name> | .wp select <name|off> | .wp beacons [on|off]")
	}
}

// waypointsHereLocked splits the saved waypoints into the player's dimension, nearest first, and
// the rest. Until the position is known every waypoint counts as here.
func (s *session) waypointsHereLocked() (here, elsewhere []nav.Waypoint) {
	wps := s.waypoints.List(s.target.ID)
	if s.nav == nil || !s.nav.Snapshot().HasPosition {
		return wps, nil
	}
	snap := s.nav.Snapshot()
	for _, wp := range wps {
		if wp.Dimension == snap.Dimension {
			here = append(here, wp)
		} else {
			elsewhere = append(elsewhere, wp)
		}
	}
	dist := func(wp nav.Waypoint) float64 { return math.Hypot(float64(wp.X-snap.X), float64(wp.Z-snap.Z)) }
	sort.SliceStable(here, func(i, j int) bool { return dist(here[i]) < dist(here[j]) })
	return here, elsewhere
}

func (s *session) handleWaypointBeaconsLocked(args []string) error {
	var next bool
	if len(args) == 0 {
		next = !s.beaconsEnabled
	} else {
		switch strings.ToLower(args[0]) {
		case "on":
			next = true
		case "off":
			next = false
		default:
			return s.say("Usage: .wp beacons [on|off]")
		}
	}
	s.beaconsEnabled = next
	if !next {
		if err := s.clearBeaconsLocked(); err != nil {
			return err
		}
		return s.say("Waypoint beacons §cOFF")
	}
	if err := s.syncBeaconsLocked(); err != nil {
		return err
	}
	return s.say("Waypoint beacons §aON")
}

func (s *session) say(msg string) error {
	s.feed.add(msg)
	return s.client.WritePacket(&packet.Text{TextType: packet.TextTypeRaw, Message: "§7[proxy]§r " + msg})
}

func defaultSessionXrayFilter() *xray.Filter {
	f, err := xray.NewFilter(xray.Config{Preset: xray.PresetAll, ThroughWalls: true})
	if err != nil {
		return xray.DefaultFilter()
	}
	return f
}

func (s *session) currentFilter() *xray.Filter {
	if s.xrayFilter == nil {
		s.xrayFilter = defaultSessionXrayFilter()
	}
	return s.xrayFilter
}

// track caches raw chunk columns near the player. Caller holds mu.
func (s *session) track(pk packet.Packet) {
	if !s.hashed || s.chunks == nil {
		return
	}
	s.chunks.Observe(pk)
	if s.worldMap != nil {
		s.worldMap.Observe(pk)
	}
}

// filter returns pk with hidden blocks swapped for glass, never modifying pk itself
// (it may be cached). Data it can't parse passes through unchanged. Caller holds mu.
func (s *session) filter(pk packet.Packet) packet.Packet {
	f := s.currentFilter()
	if s.chunks != nil {
		before := s.chunks.Stats().ParseFailures
		out := s.chunks.FilterPacket(f, pk)
		if s.chunks.Stats().ParseFailures > before {
			s.warn(fmt.Errorf("could not parse chunk payload"))
		}
		return out
	}
	out, err := f.FilterPacket(pk)
	if err != nil {
		s.warn(err)
		return pk
	}
	return out
}

func (s *session) warn(err error) {
	if !s.warned {
		s.warned = true
		s.log.Warn("x-ray could not parse chunk data; passing it through unchanged", "err", err)
	}
}
