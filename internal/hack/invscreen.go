package hack

import (
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

type invQueued struct {
	req  protocol.ItemStackRequest
	fail func()
	done func(protocol.ItemStackResponse)
}
type InvScreen struct {
	state       int // 0 closed, 1 opening, 2 ours, 3 user's
	window      byte
	wait        int
	userOpening bool
	queue       []invQueued
	pending     map[int32]bool
	pendingFail map[int32]func()
	closeAcks   map[byte]int
	nextReq     int32
	results     map[int32]func(protocol.ItemStackResponse)
	ctx         Ctx
}

// NextRequestID returns a stack request ID that no other module in this session is using.
// Odd and negative like the client's own IDs, but far below them.
func (s *InvScreen) NextRequestID() int32 {
	if s.nextReq == 0 {
		s.nextReq = -1001
	}
	id := s.nextReq
	s.nextReq -= 2
	return id
}

// Expect hands the server's answer to request id to done (which may be nil) and keeps the answer
// from the client, which never sent the request. Send calls it; call it after sending directly.
func (s *InvScreen) Expect(id int32, done func(protocol.ItemStackResponse)) {
	if s.results == nil {
		s.results = map[int32]func(protocol.ItemStackResponse){}
	}
	s.results[id] = done
}

// Send sends req through the player's inventory screen, opening it first when needed. fail runs
// if req is never sent; done gets the server's answer (see Expect).
func (s *InvScreen) Send(ctx Ctx, self uint64, req protocol.ItemStackRequest, fail func(), done func(protocol.ItemStackResponse)) error {
	if s.state == 2 || s.state == 3 {
		if err := ctx.SendToServer(&packet.ItemStackRequest{Requests: []protocol.ItemStackRequest{req}}); err != nil {
			return err
		}
		s.Expect(req.RequestID, done)
		if s.state == 2 {
			if s.pending == nil {
				s.pending = map[int32]bool{}
			}
			if len(s.pending) == 0 {
				s.wait = 0
			}
			s.pending[req.RequestID] = true
			if fail != nil {
				if s.pendingFail == nil {
					s.pendingFail = map[int32]func(){}
				}
				s.pendingFail[req.RequestID] = fail
			}
			s.ctx = ctx
		}
		return nil
	}
	if s.state == 0 && !s.userOpening {
		if err := ctx.SendToServer(&packet.Interact{ActionType: packet.InteractActionOpenInventory, TargetEntityRuntimeID: self}); err != nil {
			return err
		}
		s.state = 1
		s.wait = 0
	}
	s.queue = append(s.queue, invQueued{req, fail, done})
	return nil
}

func (s *InvScreen) cancelQueued(requestID int32) bool {
	for i, queued := range s.queue {
		if queued.req.RequestID == requestID {
			copy(s.queue[i:], s.queue[i+1:])
			s.queue[len(s.queue)-1] = invQueued{}
			s.queue = s.queue[:len(s.queue)-1]
			return true
		}
	}
	return false
}
func (s *InvScreen) abort(sendClose bool) {
	if sendClose && s.state == 2 && s.ctx != nil {
		if err := s.ctx.SendToServer(&packet.ContainerClose{WindowID: s.window, ContainerType: 0xf7}); err == nil {
			if s.closeAcks == nil {
				s.closeAcks = map[byte]int{}
			}
			s.closeAcks[s.window]++
		}
	}
	pending := s.pending
	pendingFail := s.pendingFail
	results := s.results
	queue := s.queue
	s.state = 0
	s.userOpening = false
	s.wait = 0
	s.window = 0
	s.pending = nil
	s.pendingFail = nil
	s.queue = nil
	s.ctx = nil
	for id := range pending {
		done := results[id]
		delete(results, id)
		if fail := pendingFail[id]; fail != nil {
			fail()
		} else if done != nil {
			done(protocol.ItemStackResponse{RequestID: id, Status: protocol.ItemStackResponseStatusError})
		}
	}
	for i := len(queue) - 1; i >= 0; i-- {
		if queue[i].fail != nil {
			queue[i].fail()
		}
	}
}
func (s *InvScreen) Tick() {
	if s.state != 1 && !s.userOpening && !(s.state == 2 && len(s.pending) > 0) {
		return
	}
	s.wait++
	if s.wait < 40 {
		return
	}
	s.abort(s.state == 2)
}
func (s *InvScreen) ObserveClient(pk packet.Packet) {
	switch p := pk.(type) {
	case *packet.Interact:
		if p.ActionType == packet.InteractActionOpenInventory {
			s.userOpening = true
			s.wait = 0
		}
	case *packet.ContainerClose:
		if s.state == 3 && p.WindowID == s.window {
			s.state = 0
		}
	}
}
func (s *InvScreen) ObserveServer(ctx Ctx, pk packet.Packet) bool {
	switch p := pk.(type) {
	case *packet.ContainerOpen:
		if p.ContainerType != 0xff {
			return false
		}
		ours := s.state == 1
		if !ours && !s.userOpening {
			return false
		}
		s.window = p.WindowID
		s.wait = 0
		if ours {
			s.state = 2
		} else {
			s.state = 3
			s.userOpening = false
		}
		queue := s.queue
		s.queue = nil
		for _, q := range queue {
			if err := s.Send(ctx, 0, q.req, q.fail, q.done); err != nil && q.fail != nil {
				q.fail()
			}
		}
		s.closeIfDone(ctx)
		return ours
	case *packet.ItemStackResponse:
		var kept []protocol.ItemStackResponse
		progress := false
		for _, r := range p.Responses {
			if s.pending[r.RequestID] {
				progress = true
				delete(s.pending, r.RequestID)
				delete(s.pendingFail, r.RequestID)
			}
			done, ours := s.results[r.RequestID]
			if !ours {
				kept = append(kept, r)
				continue
			}
			delete(s.results, r.RequestID)
			if done != nil {
				done(r)
			}
		}
		if progress && len(s.pending) > 0 {
			s.wait = 0
		}
		s.closeIfDone(ctx)
		if len(kept) == 0 {
			return len(p.Responses) > 0
		}
		p.Responses = kept
	case *packet.ContainerClose:
		if s.closeAcks[p.WindowID] > 0 {
			s.closeAcks[p.WindowID]--
			return true
		}
		if s.state == 2 && (p.WindowID == s.window || p.ServerSide) {
			swallow := p.WindowID == s.window
			s.abort(false)
			return swallow
		}
		if s.state == 3 && p.WindowID == s.window {
			s.state = 0
		}
	case *packet.Respawn, *packet.ChangeDimension:
		s.closeAcks = nil
		if s.state != 0 || s.userOpening || len(s.queue) > 0 || len(s.pending) > 0 {
			s.abort(false)
		}
		return false
	}
	return false
}
func (s *InvScreen) closeIfDone(ctx Ctx) {
	if s.state != 2 || len(s.pending) != 0 || len(s.queue) != 0 {
		return
	}
	if err := ctx.SendToServer(&packet.ContainerClose{WindowID: s.window, ContainerType: 0xf7}); err != nil {
		return
	}
	if s.closeAcks == nil {
		s.closeAcks = map[byte]int{}
	}
	s.closeAcks[s.window]++
	s.state = 0
	s.wait = 0
	s.ctx = nil
}
