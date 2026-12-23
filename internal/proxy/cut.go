package proxy

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

const (
	maxCutDelayMS     = 5000
	maxCutIdleSec     = 60
	defaultCutIdleSec = 12
)

// errDeliberateCut signals relay.go that the upstream connection was dropped on purpose
// via .cut or .dropcut, so auto-reconnect must not fire.
var errDeliberateCut = errors.New("deliberate upstream cut")

// observeInventoryLocked tracks the player's hotbar and held slot so .dropcut can
// build a valid drop transaction without depending on hack.Manager. Caller holds s.mu.
func (s *session) observeInventoryLocked(pk packet.Packet, fromClient bool) {
	switch p := pk.(type) {
	case *packet.MobEquipment:
		if p.WindowID != protocol.WindowIDInventory {
			return
		}
		if !fromClient && s.entityID != 0 && p.EntityRuntimeID != s.entityID {
			return
		}
		if int(p.HotBarSlot) < len(s.hotbar) {
			s.heldSlot = int(p.HotBarSlot)
		}
	case *packet.InventoryContent:
		if fromClient || p.WindowID != protocol.WindowIDInventory {
			return
		}
		for i := range s.hotbar {
			if i < len(p.Content) {
				s.hotbar[i] = p.Content[i]
			} else {
				s.hotbar[i] = protocol.ItemInstance{}
			}
		}
	case *packet.InventorySlot:
		if fromClient || p.WindowID != protocol.WindowIDInventory {
			return
		}
		if int(p.Slot) < len(s.hotbar) {
			s.hotbar[p.Slot] = p.NewItem
		}
	}
}

func (s *session) handleCutCommandLocked(args []string) error {
	if !s.privateAllowed {
		return s.say("Private modules disabled: " + s.privateReason)
	}
	if len(args) == 0 {
		state := "off"
		if s.cutArmed {
			state = fmt.Sprintf("armed (+%dms, waiting for next ItemStackRequest/InventoryTransaction)", s.cutDelay.Milliseconds())
		} else if s.cutIdle > 0 {
			state = fmt.Sprintf("idle-armed (%ds after your last item move)", int(s.cutIdle/time.Second))
		}
		return s.say(fmt.Sprintf("Cut: %s. Usage: .cut <0-%d|now|idle [1-%d]|off>", state, maxCutDelayMS, maxCutIdleSec))
	}
	sub := strings.ToLower(args[0])
	wasArmed := s.cutArmed || s.cutIdle > 0
	if sub != "idle" {
		s.disarmIdleCutLocked() // any other .cut form replaces idle mode
	}
	switch sub {
	case "idle":
		sec := defaultCutIdleSec
		if len(args) > 1 {
			n, err := strconv.Atoi(args[1])
			if err != nil || n < 1 || n > maxCutIdleSec {
				return s.say(fmt.Sprintf("Invalid idle time %q: must be 1-%d seconds.", args[1], maxCutIdleSec))
			}
			sec = n
		}
		s.cutArmed = false
		s.cutDelay = 0
		s.disarmIdleCutLocked()
		s.cutIdle = time.Duration(sec) * time.Second
		return s.say(fmt.Sprintf("Cut idle-armed (%ds): drops upstream %ds after your last item move. Don't close the screen or open chat.", sec, sec))
	case "off":
		s.cutArmed = false
		s.cutDelay = 0
		if wasArmed {
			return s.say("Cut disarmed.")
		}
		return s.say("Cut is already off.")
	case "now":
		s.cutArmed = false
		s.cutDelay = 0
		return s.executeCutLocked("now", 0, time.Now())
	case "on", "arm":
		s.cutArmed = true
		s.cutDelay = 0
		return s.say("Cut armed (+0ms): will drop upstream after next ItemStackRequest/InventoryTransaction.")
	}
	ms, err := strconv.Atoi(args[0])
	if err != nil || ms < 0 || ms > maxCutDelayMS {
		return s.say(fmt.Sprintf("Invalid cut delay %q: must be an integer 0-%d ms (or now/off).", args[0], maxCutDelayMS))
	}
	s.cutArmed = true
	s.cutDelay = time.Duration(ms) * time.Millisecond
	return s.say(fmt.Sprintf("Cut armed (+%dms): will drop upstream after next ItemStackRequest/InventoryTransaction.", ms))
}

func (s *session) handleDropCutCommandLocked() error {
	if !s.privateAllowed {
		return s.say("Private modules disabled: " + s.privateReason)
	}
	slot := s.heldSlot
	if slot < 0 || slot >= len(s.hotbar) {
		slot = 0
	}
	held := s.hotbar[slot]
	if held.Stack.NetworkID == 0 || held.Stack.Count == 0 {
		return s.say("Not holding an item to drop.")
	}
	tx := buildHotbarDropTransaction(slot, held)
	s.cutArmed = false
	s.cutDelay = 0
	start := time.Now()
	if err := s.server.WritePacket(tx); err != nil {
		return err
	}
	_ = s.server.Flush()
	return s.executeCutLocked("dropcut", 0, start)
}

// buildHotbarDropTransaction builds the InventoryTransaction NormalTransaction that
// Bedrock clients send when dropping the held stack from the hotbar (Q / drop button).
// Per gophertunnel's DropStackRequestAction doc, hotbar drops still use InventoryTransaction
// (with InventoryActionSourceWorld slot 0 + InventoryActionSourceContainer WindowIDInventory)
// rather than ItemStackRequest DropStackRequestAction.
// Protocol note: LegacyRequestID is left 0 (unverified live on 1.26.66 Realms; the connection
// is aborted immediately in the same tick so no ItemStackResponse is awaited).
func buildHotbarDropTransaction(slot int, held protocol.ItemInstance) *packet.InventoryTransaction {
	return &packet.InventoryTransaction{
		TransactionData: &protocol.NormalTransactionData{},
		Actions: []protocol.InventoryAction{
			{
				SourceType:    protocol.InventoryActionSourceWorld,
				SourceFlags:   protocol.Option(uint32(0)),
				InventorySlot: 0,
				OldItem:       protocol.ItemInstance{},
				NewItem:       held,
			},
			{
				SourceType:    protocol.InventoryActionSourceContainer,
				WindowID:      protocol.Option(int8(protocol.WindowIDInventory)),
				InventorySlot: uint32(slot),
				OldItem:       held,
				NewItem:       protocol.ItemInstance{},
			},
		},
	}
}

// maybeTriggerCut fires a one-shot armed cut after pk has been written upstream.
func (s *session) maybeTriggerCut(pk packet.Packet) error {
	var trigger string
	switch pk.(type) {
	case *packet.ItemStackRequest:
		trigger = "ItemStackRequest"
	case *packet.InventoryTransaction:
		trigger = "InventoryTransaction"
	default:
		return nil
	}

	s.mu.Lock()
	if s.cutIdle > 0 && trigger == "ItemStackRequest" {
		s.restartIdleCutLocked()
	}
	if !s.cutArmed {
		s.mu.Unlock()
		return nil
	}
	s.cutArmed = false
	delay := s.cutDelay
	s.cutDelay = 0
	s.mu.Unlock()

	// Push the triggering packet onto the wire before starting the delay and aborting,
	// because Conn.Abort drops unflushed buffered packets.
	_ = s.server.Flush()
	start := time.Now()
	if delay > 0 {
		timer := time.NewTimer(delay)
		defer timer.Stop()
		select {
		case <-timer.C:
		case <-s.server.Context().Done():
		}
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	return s.executeCutLocked(trigger, delay, start)
}

// disarmIdleCutLocked turns idle mode off and stops any pending idle timer.
func (s *session) disarmIdleCutLocked() {
	s.cutIdle = 0
	s.cutIdleGen++
	if s.cutIdleTimer != nil {
		s.cutIdleTimer.Stop()
		s.cutIdleTimer = nil
	}
}

// restartIdleCutLocked restarts the idle countdown after an item move. Caller holds s.mu.
func (s *session) restartIdleCutLocked() {
	s.cutIdleGen++
	if s.cutIdleTimer != nil {
		s.cutIdleTimer.Stop()
		s.cutIdleTimer = nil
	}
	gen, idle := s.cutIdleGen, s.cutIdle
	start := time.Now()
	s.cutIdleTimer = time.AfterFunc(idle, func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.cutIdle == 0 || s.cutIdleGen != gen || s.cutTriggered {
			return
		}
		s.disarmIdleCutLocked()
		// Abort ends serverToClient; relay.go sees cutTriggered and disconnects the client.
		_ = s.executeCutLocked("idle", idle, start)
	})
}

// executeCutLocked records the deliberate cut, logs timing, and aborts the upstream
// connection via Conn.Abort (cancels context and closes the underlying transport without
// flushing or sending a Bedrock Disconnect packet). Caller holds s.mu.
func (s *session) executeCutLocked(trigger string, delay time.Duration, start time.Time) error {
	s.cutTriggered = true
	s.cutMessage = fmt.Sprintf("Cut at +%dms. Rejoin to check.", delay.Milliseconds())
	elapsed := time.Since(start)
	s.feed.add(s.cutMessage) // the launcher's log; the game shows it on the disconnect screen
	if s.log != nil {
		s.log.Info("deliberate upstream cut",
			"trigger", trigger,
			"delay_ms", delay.Milliseconds(),
			"elapsed_ms", elapsed.Milliseconds(),
		)
	}
	if s.server != nil {
		_ = s.server.Abort()
	}
	return errDeliberateCut
}
