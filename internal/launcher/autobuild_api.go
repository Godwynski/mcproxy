package launcher

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"sort"
	"strconv"
	"strings"

	"mcproxy/internal/hack"
	"mcproxy/internal/mcstructure"
	"mcproxy/internal/proxy"
	"mcproxy/internal/worldmap"
)

const builderUploadPath = "/api/autobuild/import"

type autoBuildProvider interface {
	AutoBuildLibrary() mcstructure.Library
	AutoBuildStatus() proxy.AutoBuildView
	AutoBuildStorage() ([]mcstructure.Pos, error)
	AutoBuildControl(proxy.AutoBuildRequest) error
}

func (h *handler) registerAutoBuildRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/autobuild", h.autoBuildStatus)
	mux.HandleFunc("GET /api/autobuild/structures", h.autoBuildLibrary)
	mux.HandleFunc("GET /api/autobuild/preview", h.autoBuildPreview)
	mux.HandleFunc("GET /api/autobuild/storage", h.autoBuildStorage)
	mux.HandleFunc("POST "+builderUploadPath, h.autoBuildUpload)
	mux.HandleFunc("POST /api/autobuild/action", h.autoBuildAction)
}

func (h *handler) autoBuild(w http.ResponseWriter) (autoBuildProvider, bool) {
	p, ok := h.runtime.(autoBuildProvider)
	if !ok {
		fail(w, http.StatusServiceUnavailable, "AutoBuild needs the running proxy.")
	}
	return p, ok
}

func (h *handler) autoBuildStatus(w http.ResponseWriter, _ *http.Request) {
	if p, ok := h.autoBuild(w); ok {
		writeJSON(w, http.StatusOK, p.AutoBuildStatus())
	}
}

func (h *handler) autoBuildLibrary(w http.ResponseWriter, _ *http.Request) {
	p, ok := h.autoBuild(w)
	if !ok {
		return
	}
	items, err := p.AutoBuildLibrary().List()
	if err != nil {
		fail(w, http.StatusServiceUnavailable, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, items)
}

func (h *handler) autoBuildUpload(w http.ResponseWriter, r *http.Request) {
	p, ok := h.autoBuild(w)
	if !ok {
		return
	}
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, mcstructure.UploadLimit))
	if err != nil {
		status := http.StatusBadRequest
		if errors.As(err, new(*http.MaxBytesError)) {
			status = http.StatusRequestEntityTooLarge
		}
		fail(w, status, "Unable to read the structure upload. The limit is 24 MiB.")
		return
	}
	entry, err := p.AutoBuildLibrary().Import(r.URL.Query().Get("name"), raw)
	if err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, entry)
}

type builderPreviewCell struct {
	mcstructure.Pos
	Name string `json:"name"`
	Item string `json:"item,omitempty"`
}

type builderPreview struct {
	Entry        mcstructure.LibraryEntry      `json:"entry"`
	Size         [3]int32                      `json:"size"`
	SourceOrigin [3]int32                      `json:"source_origin"`
	Count        int                           `json:"count"`
	Cells        []builderPreviewCell          `json:"cells"`
	Colors       map[string][3]uint8           `json:"colors"` // block name -> RGB, as on the map
	Materials    []mcstructure.MaterialSummary `json:"materials"`
	Unsupported  map[string]int                `json:"unsupported,omitempty"`
}

func (h *handler) autoBuildPreview(w http.ResponseWriter, r *http.Request) {
	p, ok := h.autoBuild(w)
	if !ok {
		return
	}
	q := r.URL.Query()
	rotation, layer, mirror := 0, -1, q.Get("mirror")
	if mirror == "" {
		mirror = "none"
	}
	for key, value := range map[string]*int{"rotation": &rotation, "layer": &layer} {
		if raw := q.Get(key); raw != "" {
			number, err := strconv.Atoi(raw)
			if err != nil {
				fail(w, http.StatusBadRequest, "Invalid preview coordinates.")
				return
			}
			*value = number
		}
	}
	if rotation != mcstructure.NormalizeRotation(rotation) || mirror != mcstructure.NormalizeMirror(mirror) {
		fail(w, http.StatusBadRequest, "Choose a valid rotation and mirror.")
		return
	}
	entry, st, err := p.AutoBuildLibrary().Open(q.Get("id"))
	if err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	if layer < -1 || layer >= int(st.Size[1]) {
		fail(w, http.StatusBadRequest, "Choose a layer within the structure.")
		return
	}
	if fluids := q.Get("fluids"); fluids != "" {
		st.FillFluids(fluids == "nether")
	}
	size := st.Size
	if rotation == 90 || rotation == 270 {
		size[0], size[2] = size[2], size[0]
	}
	var region *hack.BuilderRegion
	if q.Has("min") || q.Has("max") {
		minimum, okMin := previewPosition(q.Get("min"))
		maximum, okMax := previewPosition(q.Get("max"))
		value := hack.BuilderRegion{Min: minimum, Max: maximum}
		bounds := hack.BuilderRegion{Max: mcstructure.Pos{X: size[0] - 1, Y: size[1] - 1, Z: size[2] - 1}}
		if !okMin || !okMax || !bounds.Contains(minimum) || !bounds.Contains(maximum) || !value.Contains(minimum) {
			fail(w, http.StatusBadRequest, "Choose ordered region bounds inside the rotated structure.")
			return
		}
		region = &value
	}
	inPreview := func(block mcstructure.Block) bool {
		if layer != -1 && block.Y != int32(layer) {
			return false
		}
		return region == nil || region.Contains(st.TransformLocal(mcstructure.Pos{X: block.X, Y: block.Y, Z: block.Z}, rotation, mirror))
	}
	preview := builderPreview{Entry: entry, Size: size, SourceOrigin: st.Origin,
		Cells: []builderPreviewCell{}, Colors: map[string][3]uint8{}, Materials: []mcstructure.MaterialSummary{}, Unsupported: st.SkippedByName}
	counts := map[string]int{}
	var water []mcstructure.Pos
	for _, block := range st.Blocks {
		if !inPreview(block) {
			continue
		}
		if block.Waterlogged || mcstructure.Fluid(block.Name) == "water" {
			water = append(water, mcstructure.Pos{X: block.X, Y: block.Y, Z: block.Z})
		}
		preview.Count++
		counts[block.ItemName] += block.Items()
		if top := mcstructure.Topping(block.Name); top != "" {
			counts[top]++
		}
	}
	for _, block := range st.Linked {
		if inPreview(block) {
			preview.Count++
		}
	}
	if len(water) > 0 {
		counts["minecraft:water_bucket"] = mcstructure.WaterBuckets(water)
	}
	for name, count := range counts {
		preview.Materials = append(preview.Materials, mcstructure.MaterialSummary{ItemName: name, Needed: count, Missing: count, StackSize: mcstructure.StackSizeOr64(name)})
	}
	sort.Slice(preview.Materials, func(i, j int) bool { return preview.Materials[i].ItemName < preview.Materials[j].ItemName })
	step := max(1, (preview.Count+11_999)/12_000)
	i := 0
	add := func(block mcstructure.Block) {
		if !inPreview(block) {
			return
		}
		if i%step == 0 {
			pos := st.TransformLocal(mcstructure.Pos{X: block.X, Y: block.Y, Z: block.Z}, rotation, mirror)
			item := ""
			if block.ItemName != block.Name {
				item = block.ItemName
			}
			preview.Cells = append(preview.Cells, builderPreviewCell{Pos: pos, Name: block.Name, Item: item})
			c := worldmap.BlockColor(block.Name)
			preview.Colors[block.Name] = [3]uint8{c.R, c.G, c.B}
		}
		i++
	}
	for _, block := range st.Blocks {
		add(block)
	}
	for _, block := range st.Linked {
		add(block)
	}
	writeJSON(w, http.StatusOK, preview)
}

func previewPosition(raw string) (mcstructure.Pos, bool) {
	coordinates := strings.Split(raw, ",")
	if len(coordinates) != 3 {
		return mcstructure.Pos{}, false
	}
	var values [3]int32
	for i, value := range coordinates {
		number, err := strconv.ParseInt(value, 10, 32)
		if err != nil {
			return mcstructure.Pos{}, false
		}
		values[i] = int32(number)
	}
	return mcstructure.Pos{X: values[0], Y: values[1], Z: values[2]}, true
}

func (h *handler) autoBuildAction(w http.ResponseWriter, r *http.Request) {
	p, ok := h.autoBuild(w)
	if !ok {
		return
	}
	var input proxy.AutoBuildRequest
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10))
	d.DisallowUnknownFields()
	if d.Decode(&input) != nil || !errors.Is(d.Decode(new(any)), io.EOF) {
		fail(w, http.StatusBadRequest, "Invalid AutoBuild command.")
		return
	}
	if err := p.AutoBuildControl(input); err != nil {
		autoBuildFail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, p.AutoBuildStatus())
}

func autoBuildFail(w http.ResponseWriter, err error) {
	status := http.StatusConflict
	if errors.Is(err, proxy.ErrAutoBuildDenied) {
		status = http.StatusForbidden
	}
	fail(w, status, err.Error())
}

func (h *handler) autoBuildStorage(w http.ResponseWriter, _ *http.Request) {
	p, ok := h.autoBuild(w)
	if !ok {
		return
	}
	found, err := p.AutoBuildStorage()
	if err != nil {
		autoBuildFail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, found)
}
