package hack

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"mcproxy/internal/mcstructure"
)

// Loading structure files and putting them in the world.

func (m *AutoBuilder) anchorAtPlayer(w *World) {
	if w == nil {
		return
	}
	m.origin = mcstructure.Pos(selfFeetPos(w))
	m.originDim = w.Self.Dimension
	m.hasOrigin = true
}

func (m *AutoBuilder) rebuildBlueprint() {
	if m.structure == nil {
		m.blueprint = nil
		return
	}
	m.blueprint = m.structure.Transform(m.displayName(), m.origin, m.rotation, m.mirror)
	m.activeLayer = 0
	m.completedAnnounced = false
	clear(m.places.inFlight)
	clear(m.lateDrops)
	clear(m.places.skipUntil)
	clear(m.attempts)
	m.dirty = true
	m.hasEval = false
}

func (m *AutoBuilder) unloadBlueprint() {
	m.structure = nil
	m.blueprint = nil
	m.loadedFile = ""
	m.hasOrigin = false
	m.activeLayer = 0
	m.placedCount = 0
	m.completedAnnounced = false
	clear(m.places.inFlight)
	clear(m.lateDrops)
	clear(m.places.skipUntil)
	clear(m.attempts)
	m.dirty = true
	m.hasEval = false
}

func (m *AutoBuilder) displayName() string {
	if m.loadedFile != "" {
		return filepath.Base(m.loadedFile)
	}
	if m.file.Value != "" {
		return filepath.Base(m.file.Value)
	}
	return "structure"
}

func (m *AutoBuilder) structureDirs() []string {
	var dirs []string
	if m.configDir != "" {
		dirs = append(dirs, filepath.Join(m.configDir, "structures"))
	}
	dirs = append(dirs, "structures")
	return dirs
}

func (m *AutoBuilder) resolveStructurePath(name string) (string, error) {
	clean := strings.TrimSpace(name)
	if clean == "" {
		return "", fmt.Errorf("specify a .mcstructure file")
	}
	candidates := []string{clean}
	if !strings.HasSuffix(strings.ToLower(clean), ".mcstructure") {
		candidates = append(candidates, clean+".mcstructure")
	}
	var search []string
	for _, c := range candidates {
		search = append(search, c)
		if !filepath.IsAbs(c) {
			for _, dir := range m.structureDirs() {
				search = append(search, filepath.Join(dir, c))
			}
		}
	}
	for _, p := range search {
		if info, err := os.Stat(p); err == nil && !info.IsDir() {
			return p, nil
		}
	}
	return "", fmt.Errorf("no structure named %q. Say .build list, or import one in the launcher (Jobs > AutoBuild)", name)
}

func (m *AutoBuilder) loadStructureFile(name string, w *World, anchor bool) error {
	path, err := m.resolveStructurePath(name)
	var st *mcstructure.Structure
	if err == nil {
		st, err = mcstructure.LoadFile(path)
	} else if id := m.importedStructure(name); id != "" {
		_, st, err = m.jobLibrary.Open(id)
	}
	if err != nil {
		return err
	}
	m.structure = st
	m.loadedFile = name
	m.file.Value = name
	if anchor || !m.hasOrigin {
		m.anchorAtPlayer(w)
	}
	m.rebuildBlueprint()
	return nil
}

// importedStructure finds a structure imported in the launcher by its name, with or without the extension.
func (m *AutoBuilder) importedStructure(name string) string {
	bare := func(s string) string {
		return strings.TrimSuffix(strings.ToLower(strings.TrimSpace(s)), ".mcstructure")
	}
	entries, _ := m.jobLibrary.List() // no library: nothing imported
	for _, e := range entries {
		if bare(e.Name) == bare(name) {
			return e.ID
		}
	}
	return ""
}

// listStructureFiles names every structure .build load knows: imported in the launcher, or put in a structures folder.
func (m *AutoBuilder) listStructureFiles() []string {
	seen := map[string]bool{}
	var files []string
	imported, _ := m.jobLibrary.List()
	for _, e := range imported {
		if !seen[e.Name] {
			seen[e.Name] = true
			files = append(files, e.Name)
		}
	}
	for _, dir := range m.structureDirs() {
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if e.IsDir() {
				continue
			}
			if strings.HasSuffix(strings.ToLower(e.Name()), ".mcstructure") && !seen[e.Name()] {
				seen[e.Name()] = true
				files = append(files, e.Name())
			}
		}
	}
	sort.Strings(files)
	return files
}
