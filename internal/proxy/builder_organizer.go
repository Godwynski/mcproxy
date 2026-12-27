package proxy

import (
	"errors"

	"mcproxy/internal/hack"
)

// BuildToolStatus describes the Builder of the active session.
func (p *Proxy) BuildToolStatus() (hack.BuildToolStatus, error) {
	m, err := p.activeHacks()
	if err != nil {
		return hack.BuildToolStatus{}, err
	}
	return m.BuildToolStatus(), nil
}

// BuildToolControl runs one Builder action in the active session.
func (p *Proxy) BuildToolControl(c hack.BuildToolCommand) error {
	m, err := p.activeHacks()
	if err != nil {
		return err
	}
	return m.BuildToolControl(c)
}

// OrganizerStatus describes the Organizer of the active session.
func (p *Proxy) OrganizerStatus() (hack.OrganizerStatus, error) {
	m, err := p.activeHacks()
	if err != nil {
		return hack.OrganizerStatus{}, err
	}
	st, ok := m.OrganizerStatus()
	if !ok {
		return st, errors.New("the Organizer is unavailable")
	}
	return st, nil
}

// OrganizerControl runs one Organizer action in the active session.
func (p *Proxy) OrganizerControl(c hack.OrganizerCommand) error {
	m, err := p.activeHacks()
	if err != nil {
		return err
	}
	return m.OrganizerControl(c)
}
