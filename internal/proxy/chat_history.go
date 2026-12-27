package proxy

import (
	"errors"

	"mcproxy/internal/social"
)

var errNoDataDir = errors.New("this proxy keeps no files")

// ChatDays lists the days with a saved chat log, newest first.
func (p *Proxy) ChatDays() ([]social.ChatDay, error) {
	dir := p.resolvedDataDir()
	if dir == "" {
		return nil, errNoDataDir
	}
	return social.ChatDays(dir)
}

// SearchChat returns saved chat lines, newest first.
func (p *Proxy) SearchChat(q social.HistoryQuery) (social.HistoryPage, error) {
	dir := p.resolvedDataDir()
	if dir == "" {
		return social.HistoryPage{}, errNoDataDir
	}
	return social.SearchChat(dir, q)
}
