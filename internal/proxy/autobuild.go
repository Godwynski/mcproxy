package proxy

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"

	"mcproxy/internal/hack"
	"mcproxy/internal/mcstructure"

	"github.com/sandertv/gophertunnel/minecraft/protocol/login"
)

var (
	ErrAutoBuildSessionChanged = errors.New("AutoBuild session changed. Refresh and try again.")
	ErrAutoBuildDenied         = errors.New("AutoBuild requires the target’s authorized player session")
)

type AutoBuildView struct {
	TargetID string              `json:"target_id"`
	Session  string              `json:"session"`
	Reason   string              `json:"reason,omitempty"`
	Build    *hack.BuilderStatus `json:"build,omitempty"`
	Defaults hack.BuilderConfig  `json:"defaults"`
}

type AutoBuildRequest struct {
	TargetID string `json:"target_id"`
	Session  string `json:"session"`
	hack.BuilderCommand
}

func (p *Proxy) AutoBuildLibrary() mcstructure.Library {
	if dir := p.resolvedDataDir(); dir != "" {
		return mcstructure.Library{Dir: filepath.Join(dir, "autobuild", "structures")}
	}
	return mcstructure.Library{}
}

func (p *Proxy) bindAutoBuild(s *session, id login.IdentityData) error {
	library := p.AutoBuildLibrary()
	if library.Dir == "" {
		return nil
	}
	identity := strings.TrimSpace(id.XUID)
	if identity == "" {
		identity = strings.ToLower(strings.TrimSpace(id.DisplayName))
	}
	if identity == "" || s.target.ID == "" {
		return ErrAutoBuildDenied
	}
	key := sha256.Sum256([]byte(s.target.ID + "\x00" + identity))
	scope := fmt.Sprintf("%x", key)
	p.mu.Lock()
	if p.autoBuildOwners == nil {
		p.autoBuildOwners = make(map[string]*session)
	}
	if p.autoBuildOwners[scope] != nil {
		p.mu.Unlock()
		return ErrAutoBuildDenied
	}
	p.autoBuildOwners[scope] = s
	s.autoBuildScope = scope
	p.mu.Unlock()
	path := filepath.Join(filepath.Dir(library.Dir), "jobs", scope+".json")
	return s.hacks.BindBuilderJob(library, path)
}

func (p *Proxy) releaseAutoBuild(s *session) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.autoBuildOwners[s.autoBuildScope] == s {
		delete(p.autoBuildOwners, s.autoBuildScope)
	}
}

func (p *Proxy) builderSession() (string, *session, error) {
	target := p.target.snapshot().ID
	p.mu.RLock()
	defer p.mu.RUnlock()
	var match *session
	denied := false
	for s := range p.sessions {
		if s.target.ID != target {
			continue
		}
		if !s.privateAllowed || s.hacks == nil || ((p.dataDir != "" || p.hacksPath != "") && s.autoBuildScope == "") {
			denied = true
			continue
		}
		if match != nil {
			return target, nil, errors.New("AutoBuild needs one active player on this target")
		}
		match = s
	}
	if match == nil {
		if denied {
			return target, nil, ErrAutoBuildDenied
		}
		return target, nil, ErrNotInGame
	}
	return target, match, nil
}

func (s *session) autoBuildGeneration() string {
	return strconv.FormatInt(s.startedAt.UnixNano(), 10)
}

func (p *Proxy) AutoBuildStatus() AutoBuildView {
	target, s, err := p.builderSession()
	view := AutoBuildView{TargetID: target, Defaults: hack.DefaultBuilderConfig()}
	if err != nil {
		view.Reason = err.Error()
		return view
	}
	status := s.hacks.BuilderStatus()
	view.Session, view.Build = s.autoBuildGeneration(), &status
	return view
}

// AutoBuildStorage lists the containers around the player that a build could take blocks from.
func (p *Proxy) AutoBuildStorage() ([]mcstructure.Pos, error) {
	_, s, err := p.builderSession()
	if err != nil {
		return nil, err
	}
	return s.hacks.BuilderStorageNear(), nil
}

func (p *Proxy) AutoBuildControl(input AutoBuildRequest) error {
	target, s, err := p.builderSession()
	if err != nil {
		return err
	}
	if input.TargetID != target || input.Session != s.autoBuildGeneration() {
		return ErrAutoBuildSessionChanged
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.hacks.BuilderControl(input.BuilderCommand)
}
