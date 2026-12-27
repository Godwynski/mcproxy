package hack

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"os"
	"slices"
	"strings"
	"time"

	"mcproxy/internal/fsutil"
	"mcproxy/internal/mcstructure"

	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

type BuilderRegion struct {
	Min mcstructure.Pos `json:"min"`
	Max mcstructure.Pos `json:"max"`
}

func (r BuilderRegion) Contains(p mcstructure.Pos) bool {
	return p.X >= r.Min.X && p.X <= r.Max.X && p.Y >= r.Min.Y && p.Y <= r.Max.Y && p.Z >= r.Min.Z && p.Z <= r.Max.Z
}

type BuilderConfig struct {
	StructureID string          `json:"structure_id"`
	Anchor      mcstructure.Pos `json:"anchor"`
	LocalAnchor mcstructure.Pos `json:"local_anchor"`
	Dimension   int32           `json:"dimension"`
	Rotation    int             `json:"rotation"`
	Mirror      string          `json:"mirror"`
	Layer       *int32          `json:"layer"`
	Region      *BuilderRegion  `json:"region"`

	Mode          string            `json:"mode"`
	Material      string            `json:"material"`
	Algorithm     string            `json:"algorithm"`
	Interval      int               `json:"interval"`
	MaxAttempts   int               `json:"max_attempts"`
	MinHealth     int               `json:"min_health"`
	MinHunger     int               `json:"min_hunger"`
	AvoidMobs     bool              `json:"avoid_mobs"`
	Defend        bool              `json:"defend"`
	AllowNight    bool              `json:"allow_night"`
	Hologram      bool              `json:"hologram"`
	AutoResume    bool              `json:"auto_resume"`
	AutoRecover   bool              `json:"auto_recover"`
	AutoEat       bool              `json:"auto_eat"`
	Foods         []string          `json:"foods"`
	Storage       []mcstructure.Pos `json:"storage"`
	ReturnUnused  bool              `json:"return_unused"`
	Deposit       []string          `json:"deposit"`
	MaxTravel     int               `json:"max_travel"`
	StepPause     int               `json:"step_pause"`
	Replace       bool              `json:"replace"`
	Terrain       bool              `json:"terrain"`
	MinTool       int               `json:"min_tool"`
	Scaffold      string            `json:"scaffold"`
	MaxScaffold   int               `json:"max_scaffold"`
	Gather        *BuilderRegion    `json:"gather"`
	Substitutions map[string]string `json:"substitutions"`
	AllowWater    bool              `json:"allow_water"`
	Furnace       *mcstructure.Pos  `json:"furnace"`
	Crafting      bool              `json:"crafting"`
	Workbench     *mcstructure.Pos  `json:"workbench"`
	FilterBlock   string            `json:"filter_block,omitempty"`
	Labels        bool              `json:"labels"`
	AutoSelect    bool              `json:"auto_select"`
	RealmSafe     bool              `json:"realm_safe"`
	// AirPlace places blocks with no neighbour to click by clicking the empty cell itself.
	AirPlace bool `json:"air_place"`
	// Reach is the placement distance in blocks; 0 (jobs saved before it existed) means builderDefaultReach.
	Reach float64 `json:"reach,omitempty"`
	// BlocksPerTick caps one placement batch; 0 means builderDefaultBatch.
	BlocksPerTick int `json:"blocks_per_tick,omitempty"`
	// LineOfSight refuses supports hidden behind other blocks. Off by default: BDS, and so Realms,
	// accepts placements through walls (measured with cmd/placebench).
	LineOfSight bool `json:"line_of_sight"`
}

func DefaultBuilderConfig() BuilderConfig {
	return BuilderConfig{Mirror: "none", Mode: "semi", Material: "inventory", Algorithm: "adaptive", Interval: 1,
		MaxAttempts: 4, MinHealth: 8, MinHunger: 8, AvoidMobs: true, AllowNight: true, Hologram: true, AutoRecover: true,
		MaxTravel: 24, MinTool: 16, Crafting: true, Labels: true, AutoSelect: true, RealmSafe: true, AirPlace: true,
		Reach: builderDefaultReach, BlocksPerTick: builderDefaultBatch, MaxScaffold: 32}
}

func (c BuilderConfig) reach() float64 {
	if c.Reach == 0 {
		return builderDefaultReach
	}
	return c.Reach
}

func (c BuilderConfig) batch() int {
	if c.BlocksPerTick == 0 {
		return builderDefaultBatch
	}
	return c.BlocksPerTick
}

// PlacementOrigin validates a transformed placement and resolves its minimum world coordinate.
func (c BuilderConfig) PlacementOrigin(s *mcstructure.Structure) (mcstructure.Pos, error) {
	if !slices.Contains([]int{0, 90, 180, 270}, c.Rotation) || mcstructure.NormalizeMirror(c.Mirror) != c.Mirror {
		return mcstructure.Pos{}, errors.New("choose a valid rotation and mirror")
	}
	if !builderContainsLocal(c.LocalAnchor, s.Size) {
		return mcstructure.Pos{}, errors.New("local anchor is outside the source structure")
	}
	size := s.Size
	if c.Rotation == 90 || c.Rotation == 270 {
		size[0], size[2] = size[2], size[0]
	}
	if c.Layer != nil && (*c.Layer < 0 || *c.Layer >= size[1]) {
		return mcstructure.Pos{}, errors.New("selected layer is outside the structure")
	}
	if c.Region != nil && (!builderContainsLocal(c.Region.Min, size) || !builderContainsLocal(c.Region.Max, size) || !c.Region.Contains(c.Region.Min)) {
		return mcstructure.Pos{}, errors.New("selected region is outside the rotated structure or has reversed bounds")
	}
	anchor := s.TransformLocal(c.LocalAnchor, c.Rotation, c.Mirror)
	x, y, z := int64(c.Anchor.X)-int64(anchor.X), int64(c.Anchor.Y)-int64(anchor.Y), int64(c.Anchor.Z)-int64(anchor.Z)
	low, high, ok := buildRange(c.Dimension)
	if !ok {
		return mcstructure.Pos{}, errors.New("choose a supported Bedrock dimension")
	}
	const border = 29_999_984
	if x < -border || z < -border || x+int64(size[0])-1 > border || z+int64(size[2])-1 > border ||
		y < int64(low) || y+int64(size[1])-1 > int64(high) {
		return mcstructure.Pos{}, errors.New("structure extends outside the dimension’s Survival build bounds")
	}
	return mcstructure.Pos{X: int32(x), Y: int32(y), Z: int32(z)}, nil
}

// buildRange is the lowest and highest Y a block can have in a dimension; ok is false for an unknown one.
func buildRange(dim int32) (low, high int32, ok bool) {
	switch dim {
	case packet.DimensionOverworld:
		return -64, 319, true
	case packet.DimensionNether:
		return 0, 127, true
	case packet.DimensionEnd:
		return 0, 255, true
	}
	return 0, 0, false
}

func builderContainsLocal(p mcstructure.Pos, size [3]int32) bool {
	return p.X >= 0 && p.X < size[0] && p.Y >= 0 && p.Y < size[1] && p.Z >= 0 && p.Z < size[2]
}

func (c BuilderConfig) selected(b mcstructure.PlacedBlock) bool {
	return (c.Layer == nil || b.Layer == *c.Layer) && (c.Region == nil || c.Region.Contains(b.Local))
}

// builderMaxStorage is how many containers a job may take blocks from.
const builderMaxStorage = 64

func (c BuilderConfig) automatic() bool {
	return c.Mode == "automatic" || c.Mode == "full"
}

func (c BuilderConfig) usesStorage() bool {
	return c.automatic() && (c.Material == "storage" || c.Material == "full")
}

func (c BuilderConfig) usesGathering() bool {
	return c.automatic() && (c.Material == "gather" || c.Material == "full") && c.Gather != nil
}

func (c BuilderConfig) usesFurnace() bool {
	return c.Mode == "full" && c.Material == "full" && c.Furnace != nil
}

func (c BuilderConfig) usesCrafting() bool {
	return c.Mode == "full" && c.Material == "full" && c.Crafting
}

func (c BuilderConfig) validate() error {
	if !slices.Contains([]string{"manual", "semi", "automatic", "full"}, c.Mode) ||
		!slices.Contains([]string{"inventory", "storage", "gather", "full"}, c.Material) ||
		!slices.Contains([]string{"adaptive", "bottom_up", "nearest", "materials", "sections"}, c.Algorithm) {
		return errors.New("choose a supported build mode, supply mode, and construction order")
	}
	if c.Interval < 1 || c.Interval > 20 || c.MaxAttempts < 1 || c.MaxAttempts > 20 ||
		c.MinHealth < 1 || c.MinHealth > 20 || c.MinHunger < 1 || c.MinHunger > 20 ||
		c.MaxTravel < 1 || c.MaxTravel > 48 || c.MinTool < 1 || c.MinTool > 1000 ||
		c.StepPause < 0 || c.StepPause > 20 || len(c.Storage) > builderMaxStorage || c.MaxScaffold < 0 || c.MaxScaffold > 128 ||
		c.Reach != 0 && (c.Reach < 2 || c.Reach > builderMaxReach) || c.BlocksPerTick < 0 || c.BlocksPerTick > builderMaxBatch {
		return errors.New("one or more job settings are outside their allowed range")
	}
	for _, p := range c.Storage {
		if !validBuilderWorldPos(p) {
			return errors.New("invalid storage coordinates")
		}
	}
	if c.Material == "storage" && len(c.Storage) == 0 {
		return errors.New("designate at least one storage container")
	}
	if (c.ReturnUnused || len(c.Deposit) > 0) && len(c.Storage) == 0 {
		return errors.New("designate a storage container for surplus materials")
	}
	if (c.Material == "gather" && c.Gather == nil) || (c.Gather != nil &&
		(!c.Gather.Contains(c.Gather.Min) || !validBuilderWorldPos(c.Gather.Min) || !validBuilderWorldPos(c.Gather.Max))) {
		return errors.New("gathering requires an explicitly selected world region")
	}
	if c.Furnace != nil && !validBuilderWorldPos(*c.Furnace) {
		return errors.New("invalid furnace coordinates")
	}
	if c.Workbench != nil && !validBuilderWorldPos(*c.Workbench) {
		return errors.New("invalid crafting table coordinates")
	}
	if c.Scaffold != "" && !slices.Contains([]string{"minecraft:dirt", "minecraft:cobblestone", "minecraft:netherrack"}, c.Scaffold) {
		return errors.New("choose dirt, cobblestone, or netherrack for temporary supports")
	}
	if len(c.Foods) > 24 || len(c.Deposit) > 24 || len(c.Substitutions) > 64 {
		return errors.New("too many food choices or material substitutions")
	}
	for _, name := range c.Deposit {
		if !strings.HasPrefix(name, "minecraft:") || isProtectedHotbarItem(name) {
			return fmt.Errorf("protected or invalid deposit item %q", name)
		}
	}
	for _, name := range c.Foods {
		if !autoeatIsFood(name) || !strings.HasPrefix(name, "minecraft:") {
			return fmt.Errorf("unknown food %q", name)
		}
	}
	return nil
}

func validBuilderWorldPos(p mcstructure.Pos) bool {
	return p.X >= -29_999_984 && p.X <= 29_999_984 && p.Z >= -29_999_984 && p.Z <= 29_999_984 && p.Y >= -64 && p.Y <= 319
}

type BuilderCommand struct {
	Mode        string           `json:"mode,omitempty"`
	Action      string           `json:"action"`
	Config      *BuilderConfig   `json:"config,omitempty"`
	Cell        *mcstructure.Pos `json:"cell,omitempty"`
	Layer       *int32           `json:"layer,omitempty"`
	FilterBlock *string          `json:"filter_block,omitempty"`
}

type builderJob struct {
	Config               BuilderConfig        `json:"config"`
	State                string               `json:"state"`
	Skipped              []mcstructure.Pos    `json:"skipped,omitempty"`
	Placed               int                  `json:"placed"`
	Ticks                uint64               `json:"ticks"`
	Updated              time.Time            `json:"updated"`
	Scaffolds            []builderScaffold    `json:"scaffolds,omitempty"`
	Smelting             *builderSmeltBatch   `json:"smelting,omitempty"`
	TerrainSkippedLayers []int32              `json:"terrain_skipped_layers,omitempty"`
	Loans                []builderStorageLoan `json:"loans,omitempty"`
	Box                  *builderBox          `json:"box,omitempty"` // the player's shulker box on the ground
	Returned             int                  `json:"returned"`
	CompletedAt          *time.Time           `json:"completed_at,omitempty"`
}

type builderScaffold struct {
	Pos       mcstructure.Pos `json:"pos"`
	ID        uint32          `json:"runtime_id"`
	Confirmed bool            `json:"confirmed"`
}

type BuilderIssue struct {
	Pos   mcstructure.Pos `json:"pos"`
	Block string          `json:"block"`
	Found string          `json:"found,omitempty"`
	Kind  string          `json:"kind"`
}

type BuilderStatus struct {
	State             string                        `json:"state"`
	Activity          string                        `json:"activity"`
	Name              string                        `json:"name,omitempty"`
	Config            BuilderConfig                 `json:"config"`
	Size              [3]int32                      `json:"size"`
	Origin            mcstructure.Pos               `json:"origin"`
	Layer             int32                         `json:"layer"`
	Total             int                           `json:"total"`
	Done              int                           `json:"done"`
	Remaining         int                           `json:"remaining"`
	Wrong             int                           `json:"wrong"`
	Misplaced         int                           `json:"misplaced"`
	UnloadedAir       int                           `json:"unloaded_air"`
	Unloaded          int                           `json:"unloaded"`
	Skipped           int                           `json:"skipped"`
	Placed            int                           `json:"placed"`
	AttemptsExhausted int                           `json:"attempts_exhausted"`
	Ready             int                           `json:"ready"`
	Unsupported       map[string]int                `json:"unsupported,omitempty"`
	Dry               int                           `json:"dry,omitempty"` // waterlogged blocks that stand without their water
	Accuracy          float64                       `json:"accuracy"`
	Rate              float64                       `json:"rate"`
	ETA               int                           `json:"eta_seconds,omitempty"`
	Materials         []mcstructure.MaterialSummary `json:"materials"`
	Issues            []BuilderIssue                `json:"issues"`
	Events            []string                      `json:"events"`
	Player            LiveState                     `json:"player"`
	Scaffolds         int                           `json:"scaffolds"`
	SupportHave       int                           `json:"support_have"` // support blocks carried
	Smelting          int                           `json:"smelting"`
	Returned          int                           `json:"returned"`
	Peeking           bool                          `json:"peeking,omitempty"`
	CompletedAt       *time.Time                    `json:"completed_at,omitempty"`
}

func (m *Manager) BindBuilderJob(library mcstructure.Library, path string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	b, ok := m.byID["autobuilder"].(*AutoBuilder)
	if !ok {
		return errors.New("AutoBuild is unavailable")
	}
	b.jobLibrary, b.jobPath = library, path
	b.journal.open(path)
	if path == "" {
		return nil
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var job builderJob
	if err := json.Unmarshal(data, &job); err != nil {
		return fmt.Errorf("load AutoBuild job: %w", err)
	}
	// Bedrock may reuse its inventory stack IDs after a reconnect.
	job.Loans = nil
	bp, structure, err := b.prepareJob(job.Config)
	if err != nil {
		return err
	}
	b.installJob(&job, bp, structure)
	if job.State == "running" && job.Config.AutoResume {
		b.activateJob(m.world)
		b.addJobEvent("Recovered saved job. Checking the current world.")
	} else if job.State == "running" || job.State == "preview" || job.State == "cleanup" || job.State == "emergency" {
		job.State = "paused" // "emergency" was a separate stop in older versions
		b.activity = "Recovered saved job. Resume when ready."
	}
	return nil
}

func (m *Manager) BuilderControl(command BuilderCommand) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	b, ok := m.byID["autobuilder"].(*AutoBuilder)
	if !ok || m.stopped {
		return errors.New("AutoBuild needs a connected player")
	}
	return b.controlJob(m.ctx, m.world, command)
}

func (b *AutoBuilder) prepareJob(config BuilderConfig) (*mcstructure.Blueprint, *mcstructure.Structure, error) {
	if err := config.validate(); err != nil {
		return nil, nil, err
	}
	entry, structure, err := b.jobLibrary.Open(config.StructureID)
	if err != nil {
		return nil, nil, err
	}
	if config.AllowWater {
		structure.FillFluids(config.Dimension == packet.DimensionNether)
	}
	origin, err := config.PlacementOrigin(structure)
	if err != nil {
		return nil, nil, err
	}
	bp := structure.Transform(entry.Name, origin, config.Rotation, config.Mirror)
	if err := applyBuilderSubstitutions(bp, config.Substitutions); err != nil {
		return nil, nil, err
	}
	selected := false
	for _, block := range bp.Blocks {
		if config.selected(block) {
			selected = true
			break
		}
	}
	if !selected && !(config.Terrain && structure.HasAir()) { // a plan may only clear blocks away
		return nil, nil, errors.New("the selected area has no placeable blocks")
	}
	return bp, structure, nil
}

func (b *AutoBuilder) installJob(job *builderJob, bp *mcstructure.Blueprint, structure *mcstructure.Structure) {
	b.job, b.blueprint, b.structure = job, bp, structure
	c := job.Config
	b.origin, b.originDim, b.hasOrigin = bp.Origin, c.Dimension, true
	b.loadedFile, b.file.Value, b.rotation, b.mirror = bp.Name, bp.Name, c.Rotation, c.Mirror
	b.activeLayer, b.placedCount = 0, job.Placed
	b.layerMode.Value = "auto"
	if c.Layer != nil {
		b.activeLayer, b.layerMode.Value = *c.Layer, "single"
	}
	b.delay.Value, b.maxAttempts.Value = c.Interval, c.MaxAttempts
	b.minHealth.Value, b.minHunger.Value, b.avoidMobs.Value, b.allowNight.Value = c.MinHealth, c.MinHunger, c.AvoidMobs, c.AllowNight
	b.strictStates.Value, b.smartOrient.Value, b.autoPull.Value, b.hologram.Value = true, true, true, c.Hologram
	b.filterBlock.Value = normalizeBuilderFilter(c.FilterBlock)
	b.showLabels.Value = c.Labels
	b.autoSelect.Value = c.AutoSelect
	b.airPlace.Value = c.AirPlace
	b.realmSafe.Value = c.RealmSafe || b.isRealmTarget
	b.reach.Value, b.blocksPerTick.Value, b.lineOfSight.Value = c.reach(), c.batch(), c.LineOfSight
	b.skipCells = make(map[mcstructure.Pos]bool, len(job.Skipped))
	for _, pos := range job.Skipped {
		b.skipCells[pos] = true
	}
	clear(b.attempts)
	b.completedAnnounced, b.dirty, b.hasEval = false, true, false
	b.finishCleanupStarted = false
	b.terrainReport = builderTerrainReport{}
	b.eater = NewAutoEat()
	b.eater.threshold.Value = min(c.MinHunger, 19)
	foods := c.Foods
	if len(foods) == 0 {
		foods = []string{"minecraft:bread", "minecraft:cooked_beef", "minecraft:cooked_porkchop", "minecraft:cooked_chicken",
			"minecraft:cooked_mutton", "minecraft:cooked_cod", "minecraft:cooked_salmon", "minecraft:baked_potato", "minecraft:apple"}
	}
	b.eater.allowedFoods = setOf(foods...)
}

func (b *AutoBuilder) persistJob(job *builderJob) error {
	if b.jobPath == "" {
		return nil
	}
	job.Updated = time.Now().UTC()
	return fsutil.WriteJSONAtomic(b.jobPath, job, 0o600)
}

func (b *AutoBuilder) checkpoint() error {
	if b.job == nil {
		return nil
	}
	b.job.Placed = b.placedCount
	return errors.Join(b.persistJob(b.job), b.journal.save(b.job.State != "running"))
}

func (b *AutoBuilder) activateJob(w *World) {
	b.resetTransient(w)
	b.completedAnnounced = false
	if b.job.State == "preview" || b.job.Config.Mode == "manual" {
		b.mode.Value = "preview"
	} else {
		b.mode.Value = "build"
	}
	b.repairing = b.job.Config.Replace && b.job.Config.Mode != "manual"
	b.setEnabled(true)
}

func (b *AutoBuilder) controlJob(ctx Ctx, w *World, command BuilderCommand) error {
	if command.Action == "configure" {
		if b.pendingInv != nil {
			return errors.New("wait for the server to finish the current inventory change")
		}
		if command.Config == nil {
			return errors.New("job configuration is required")
		}
		if b.job != nil && b.job.State == "running" {
			return errors.New("stop the build before applying settings")
		}
		if b.job != nil {
			b.checkSupports(w)
		}
		if b.job != nil && len(b.job.Scaffolds) > 0 {
			return errors.New("support blocks of the last build still stand: press Remove scaffolding first")
		}
		if b.job != nil && b.job.Smelting != nil {
			return errors.New("collect the active furnace batch before applying a different job")
		}
		wasPreview := b.job != nil && b.job.State == "preview"
		wasPeeking := b.peeking
		bp, structure, err := b.prepareJob(*command.Config)
		if err != nil {
			return err
		}
		cfg := *command.Config
		state := "ready"
		if wasPreview {
			state = "preview"
			cfg.Hologram = true
		}
		job := &builderJob{Config: cfg, State: state}
		if b.job != nil {
			job.Box = b.job.Box
		}
		if err := b.persistJob(job); err != nil {
			return err
		}
		b.stopBuilderRuntime(ctx, w)
		_ = b.clearPeek(ctx)
		_ = b.clearHologram(ctx)
		b.clearHUD(w)
		b.setEnabled(false)
		b.installJob(job, bp, structure)
		b.terrainReport = b.checkTerrain(w)
		if wasPreview {
			b.activateJob(w)
			if wasPeeking {
				_, _ = b.enablePeek(ctx, w)
			}
			b.addJobEvent("Preview placement updated")
		} else {
			b.addJobEvent("Job configured")
		}
		return nil
	}
	if b.job == nil {
		return errors.New("configure a build job first")
	}
	next := *b.job
	next.Placed = b.placedCount
	switch command.Action {
	case "start", "resume", "restart":
		if !builderSurvival(w) || w.Self.Dead {
			return errors.New("a living Survival player is required")
		}
		if w.Self.Dimension != b.originDim || w.BlockIDAt == nil || w.Self.Pos.Y() > 512 || w.Self.Pos.Y() < -128 {
			return errors.New("join the job’s dimension with a readable block cache")
		}
		if b.job.State == "running" && command.Action == "restart" {
			return errors.New("stop the build before restarting")
		}
		if b.job.State == "running" && (command.Action == "start" || command.Action == "resume") {
			return nil
		}
		_ = b.clearPeek(ctx)
		b.checkSupports(w)
		next.Scaffolds, next.Box = b.job.Scaffolds, b.job.Box
		next.State = "running"
		if command.Action == "restart" {
			next.Skipped, next.Ticks, next.Placed = nil, 0, 0
			next.TerrainSkippedLayers = nil
			next.CompletedAt, next.Returned = nil, 0
		}
	case "preview":
		next.State = "preview"
		next.Config.Hologram = true
		b.hologram.Value = true
	case "set_mode":
		next.Config.Mode = command.Mode
		if err := next.Config.validate(); err != nil {
			return err
		}
	case "set_options":
		// Toggles that are safe to change while building; placement, mode and supply need a pause.
		c := command.Config
		if c == nil {
			return errors.New("job configuration is required")
		}
		next.Config.AirPlace, next.Config.AutoSelect, next.Config.RealmSafe = c.AirPlace, c.AutoSelect, c.RealmSafe
		next.Config.AvoidMobs, next.Config.AllowNight = c.AvoidMobs, c.AllowNight
		next.Config.Reach, next.Config.BlocksPerTick, next.Config.LineOfSight = c.Reach, c.BlocksPerTick, c.LineOfSight
		next.Config.Scaffold, next.Config.MaxScaffold = c.Scaffold, c.MaxScaffold
		if err := next.Config.validate(); err != nil {
			return err
		}
		b.airPlace.Value, b.autoSelect.Value, b.realmSafe.Value = c.AirPlace, c.AutoSelect, c.RealmSafe || b.isRealmTarget
		b.avoidMobs.Value, b.allowNight.Value = c.AvoidMobs, c.AllowNight
		b.reach.Value, b.blocksPerTick.Value, b.lineOfSight.Value = next.Config.reach(), next.Config.batch(), c.LineOfSight
		b.dirty, b.hasEval = true, false
	case "set_filter":
		if command.FilterBlock != nil {
			next.Config.FilterBlock = normalizeBuilderFilter(*command.FilterBlock)
		}
		b.filterBlock.Value = next.Config.FilterBlock
		b.dirty = true
		b.hasEval = false
	case "set_layer":
		if command.Layer != nil {
			if *command.Layer < 0 || int(*command.Layer) >= len(b.blueprint.Layers) {
				return errors.New("choose a layer within the structure")
			}
			v := *command.Layer
			next.Config.Layer = &v
			b.activeLayer = v
			b.layerMode.Value = "single"
		} else {
			next.Config.Layer = nil
			b.layerMode.Value = "auto"
		}
		b.dirty = true
		b.hasEval = false
	case "peek_solid":
		if b.job.State == "running" || b.job.State == "cleanup" {
			return errors.New("stop the build before the solid peek")
		}
		if b.peeking {
			if err := b.clearPeek(ctx); err != nil {
				return err
			}
			b.addJobEvent("Solid peek cleared")
			return nil
		}
		count, err := b.enablePeek(ctx, w)
		if err != nil {
			return err
		}
		msg := fmt.Sprintf("Solid peek showing %d blocks", count)
		if n := len(b.peekPending); n > 0 {
			msg += fmt.Sprintf(" (%d more once their chunks load)", n)
		}
		b.addJobEvent(msg)
		return nil
	case "remove_scaffolds":
		if !builderSurvival(w) || w.Self.Dead || w.Self.Dimension != b.originDim || len(next.Scaffolds) == 0 {
			return errors.New("join the job’s Survival world to remove its temporary supports")
		}
		next.State = "cleanup"
	case "release_furnace":
		if next.State == "running" || b.pendingInv != nil || next.Smelting == nil {
			return errors.New("pause the job and wait for any active inventory response to release the furnace")
		}
		next.Smelting = nil
	case "pause", "stop":
		next.State = map[string]string{"pause": "paused", "stop": "stopped"}[command.Action]
		b.job.State = next.State
		_ = b.OnDisable(ctx, w)
		b.setEnabled(false)
		if box := next.Box; box != nil {
			b.addJobEvent(fmt.Sprintf("Your shulker box is still at %d %d %d. Take it with you, or press Start to go on.", box.Pos.X, box.Pos.Y, box.Pos.Z))
		}
	case "verify":
		b.forgetFailures()
		b.terrainReport = b.checkTerrain(w)
		b.addJobEvent("Rechecked the structure against loaded world blocks")
		return nil
	case "skip_block", "skip_layer":
		var err error
		next.Skipped, err = b.collectSkips(command)
		if err != nil {
			return err
		}
		if command.Action == "skip_layer" {
			layer := b.activeLayer
			if command.Layer != nil {
				layer = *command.Layer
			}
			if !slices.Contains(next.TerrainSkippedLayers, layer) {
				next.TerrainSkippedLayers = append(slices.Clone(next.TerrainSkippedLayers), layer)
			}
		}
		b.completedAnnounced = false
	default:
		return fmt.Errorf("unknown AutoBuild action %q", command.Action)
	}
	if err := b.persistJob(&next); err != nil {
		return err
	}
	b.job = &next
	if command.Action == "set_options" {
		b.addJobEvent("Live settings updated")
		return nil
	}
	if command.Action == "set_filter" {
		if b.peeking {
			_, _ = b.enablePeek(ctx, w)
		}
		b.addJobEvent("Block filter updated")
		return nil
	}
	if command.Action == "set_layer" {
		if b.peeking {
			_, _ = b.enablePeek(ctx, w)
		}
		if next.Config.Layer != nil {
			b.addJobEvent(fmt.Sprintf("Focused on layer %d", *next.Config.Layer))
		} else {
			b.addJobEvent("Showing all layers (auto)")
		}
		return nil
	}
	if command.Action == "set_mode" {
		b.stopBuilderRuntime(ctx, w)
		if next.State == "running" || next.State == "preview" {
			b.activateJob(w)
			b.repairing = next.Config.Replace && next.Config.Mode != "manual"
		}
		b.addJobEvent("Switched to " + next.Config.Mode + " mode")
		return nil
	}
	if command.Action == "start" || command.Action == "resume" || command.Action == "restart" {
		b.forgetFailures()
		b.skipCells = make(map[mcstructure.Pos]bool, len(next.Skipped))
		for _, pos := range next.Skipped {
			b.skipCells[pos] = true
		}
	}
	if command.Action == "skip_block" || command.Action == "skip_layer" {
		for _, pos := range next.Skipped {
			b.skipCells[pos] = true
		}
		b.terrainReport = b.checkTerrain(w)
	}
	b.placedCount = next.Placed
	if next.State == "running" || next.State == "preview" {
		if command.Action != "skip_block" && command.Action != "skip_layer" {
			b.stopBuilderRuntime(ctx, w)
			b.activateJob(w)
			b.repairing = next.Config.Replace && next.Config.Mode != "manual"
		}
	} else if next.State == "cleanup" {
		b.stopBuilderRuntime(ctx, w)
		b.activateJob(w)
		b.mode.Value = "build"
		b.cleanupOnly, b.cleaning = true, true
	} else {
		b.activity = ""
	}
	b.addJobEvent("Job " + next.State + " · " + command.Action)
	return nil
}

func (b *AutoBuilder) collectSkips(c BuilderCommand) ([]mcstructure.Pos, error) {
	skips := slices.Clone(b.job.Skipped)
	if c.Action == "skip_block" {
		if c.Cell == nil {
			return nil, errors.New("choose a block from the verification list")
		}
		i, ok := b.blueprint.ByPos[*c.Cell]
		if (!ok || !b.job.Config.selected(b.blueprint.Blocks[i])) && !b.plannedAir(*c.Cell) {
			return nil, errors.New("that block is outside the selected build")
		}
		if !b.skipCells[*c.Cell] {
			skips = append(skips, *c.Cell)
		}
		return skips, nil
	}
	layer := b.activeLayer
	if c.Layer != nil {
		layer = *c.Layer
	}
	if layer < 0 || int(layer) >= len(b.blueprint.Layers) {
		return nil, errors.New("choose a valid layer")
	}
	for _, i := range b.blueprint.Layers[layer] {
		cell := b.blueprint.Blocks[i]
		if b.job.Config.selected(cell) && !b.skipCells[cell.Pos] {
			skips = append(skips, cell.Pos)
		}
	}
	return skips, nil
}

func (b *AutoBuilder) addJobEvent(event string) {
	b.activity = event
	if n := len(b.events); n > 0 && b.events[n-1] == event {
		return
	}
	if len(b.events) == 32 {
		b.events = b.events[1:]
	}
	b.events = append(b.events, event)
}

func (b *AutoBuilder) scoped(cell mcstructure.PlacedBlock) bool {
	return b.job == nil || b.job.Config.selected(cell)
}

// forgetFailures gives the blocks the build gave up on another try.
func (b *AutoBuilder) forgetFailures() {
	clear(b.attempts)
	clear(b.places.skipUntil)
	clear(b.excavation.tries)
	clear(b.craftRejected)
}

// builderWaiting marks a build with nothing to place right now; BuilderStatus says why.
const builderWaiting = "waiting"

// builderLookTicks is how long Full auto may find nothing to do before the status names a reason: every
// kind of walk gets its turn (builderPlanWait) in that time.
const builderLookTicks = 3 * builderPlanWait

// waitReason names the nearest block that the player carries and that is not placed yet, and what it needs.
func (b *AutoBuilder) waitReason(w *World, materials []mcstructure.MaterialSummary) string {
	if tool, at := b.missingTool(w); tool != "" {
		what := "farmland"
		if strings.HasSuffix(tool, "candle") {
			return fmt.Sprintf("Get a %s for the cake at %d %d %d.", plainName(tool), at.X, at.Y, at.Z)
		}
		if tool == "shovel" {
			what = "path"
		}
		return fmt.Sprintf("Get a %s to turn the dirt at %d %d %d into %s.", tool, at.X, at.Y, at.Z, what)
	}
	missing, carried := "", map[string]bool{}
	for _, row := range materials {
		if row.Missing > 0 && row.Boxed > 0 && row.Have == 0 {
			switch {
			case b.job == nil || !b.job.Config.automatic():
				return "Take " + plainName(row.ItemName) + " out of your shulker box."
			case len(b.nextLoad(w, freeSlots(w))) == 0:
				return "Your inventory is full. Make room for " + plainName(row.ItemName) + " from your shulker box."
			}
		}
		if row.Have > 0 {
			carried[row.ItemName] = true
		} else if missing == "" {
			missing = row.ItemName
		}
	}
	if missing != "" && b.storage.refused >= builderMaxRefusals {
		return "The server refuses to move blocks out of " + b.containerName(b.storage.pos) + "."
	}
	if at, ok := b.seenIn(missing); ok && len(b.nextLoad(w, freeSlots(w)-1)) == 0 {
		return "Your inventory is full. Make room for " + plainName(missing) + " from " + b.containerName(at) + "."
	}
	if len(carried) == 0 && missing != "" {
		return "Out of blocks. Get " + plainName(missing) + " to go on."
	}
	// The nearest block that could go on now, else one that hangs free, else one in unloaded chunks.
	var next, hanging, hidden mcstructure.PlacedBlock
	flowing, blocked := false, 0
	var refused, behind mcstructure.PlacedBlock
	eye, dist, hangDist, hiddenDist := w.Self.Pos, math.Inf(1), math.Inf(1), math.Inf(1)
	for _, block := range b.blueprint.Blocks {
		d := blockCenterDist(eye, [3]int32{block.Pos.X, block.Pos.Y, block.Pos.Z})
		if !b.scoped(block) || b.skipCells[block.Pos] {
			continue
		}
		state, _, _ := b.classifyWorldCell(w, block)
		if state == cellWrong {
			if blocked++; blocked == 1 || d < blockCenterDist(eye, [3]int32{behind.Pos.X, behind.Pos.Y, behind.Pos.Z}) {
				behind = block
			}
		}
		if d >= dist {
			continue
		}
		if b.fillsItself(w, block.Pos) {
			flowing = true
			continue
		}
		if block = b.now(w, block); !carried[block.ItemName] {
			continue
		}
		switch {
		case b.attempts[block.Pos] >= b.maxAttempts.Value:
			if state == cellEmpty {
				refused = block
			}
		case state == cellUnloaded && d < hiddenDist:
			hidden, hiddenDist = block, d
		case state == cellNeedsMore, state == cellEmpty && !b.needsSupport(w, block) && !b.waitsForPool(w, block):
			next, dist = block, d
		case state == cellEmpty && d < hangDist:
			hanging, hangDist = block, d
		}
	}
	switch {
	case !math.IsInf(dist, 1):
	case !math.IsInf(hangDist, 1):
		next, dist = hanging, hangDist
	case !math.IsInf(hiddenDist, 1):
		return fmt.Sprintf("The rest of the build is too far away to see. Go to %d %d %d.", hidden.Pos.X, hidden.Pos.Y, hidden.Pos.Z)
	case refused.Name != "":
		return fmt.Sprintf("The server refused %s at %d %d %d %d times. Press Verify to try it again.", plainName(refused.ItemName), refused.Pos.X, refused.Pos.Y, refused.Pos.Z, b.maxAttempts.Value)
	case flowing:
		return "The water is flowing into the rest of the pool."
	case blocked > 0 && !b.repairing:
		_, _, name := b.blockInfoAt(w, behind.Pos)
		text := fmt.Sprintf("Something else stands where the build goes: %s at %d %d %d", plainName(name), behind.Pos.X, behind.Pos.Y, behind.Pos.Z)
		if blocked > 1 {
			text += fmt.Sprintf(" and %d more", blocked-1)
		}
		return text + ". Break it, or allow breaking conflicting blocks."
	case missing != "":
		return "Get " + plainName(missing) + " to go on."
	default:
		return "Checking the build."
	}
	for range 8 { // down to the first block that nothing else has to come before
		base, ok := b.missingBase(w, next, carried)
		if !ok {
			break
		}
		if !carried[base.ItemName] {
			return fmt.Sprintf("Get %s to go on. The %s at %d %d %d goes on it.", plainName(base.ItemName), plainName(next.ItemName), next.Pos.X, next.Pos.Y, next.Pos.Z)
		}
		next, dist = base, blockCenterDist(eye, [3]int32{base.Pos.X, base.Pos.Y, base.Pos.Z})
	}
	return fmt.Sprintf("Next is %s at %d %d %d: %s.", plainName(next.ItemName), next.Pos.X, next.Pos.Y, next.Pos.Z, b.waitNeed(w, next, dist <= b.reach.Value))
}

// missingBase returns the block of the build that has to stand before next can be placed on it, a carried one
// if there is one.
func (b *AutoBuilder) missingBase(w *World, next mcstructure.PlacedBlock, carried map[string]bool) (base mcstructure.PlacedBlock, found bool) {
	_, placeable := mcstructure.PlanPlacement(next, func(pos mcstructure.Pos) (bool, string) { return b.supportAt(w, pos) }, false)
	_, inAir := mcstructure.PlanAirPlacement(next, nil)
	if placeable || inAir && b.airPlace.Value {
		return base, false
	}
	mcstructure.PlanPlacementWhere(next, func(mcstructure.Pos) (bool, string) { return true, "minecraft:stone" }, false, func(plan mcstructure.PlacementPlan) bool {
		if i, ok := b.blueprint.ByPos[plan.Support]; ok {
			block := b.blueprint.Blocks[i]
			state, _, _ := b.classifyWorldCell(w, block)
			if state == cellEmpty && !b.skipCells[block.Pos] && (!found || !carried[base.ItemName] && carried[block.ItemName]) {
				base, found = block, true
			}
		}
		return false
	})
	return base, found
}

func (b *AutoBuilder) waitNeed(w *World, next mcstructure.PlacedBlock, near bool) string {
	auto, support := b.job != nil && b.job.Config.automatic(), ""
	if b.job != nil {
		support = b.job.Config.Scaffold
	}
	below := beside(next.Pos, mcstructure.Pos{Y: -1})
	switch fluid := mcstructure.Fluid(next.Name); {
	case fluid != "" && b.waitsForPool(w, next) && b.plannedFluid(w, below) == fluid && b.sourceAt(w, below) != fluid:
		return "the pool under it fills up first"
	case fluid != "" && !b.pool(w, next.Pos).held:
		return "it would flow out. Close its pool on every side and under it"
	case fluid != "" && b.pool(w, next.Pos).falls && !b.settled(w, next.Layer):
		return "it runs down from there, so the blocks around it come first"
	case fluid != "" && b.inPool(w, w.Self.Feet(), next.Pos):
		return "you stand where it flows. Step out of the pool"
	case fluid == "" && b.waitsForPool(w, next) && next.Waterlogged:
		return "the water that it stands in comes first"
	case fluid == "" && b.waitsForPool(w, next):
		return "the water or lava under it comes first"
	}
	x, y, z := float32(next.Pos.X)+0.5, float32(next.Pos.Y), float32(next.Pos.Z)+0.5
	if b.smartOrient.Value && !mcstructure.TurnsRight(next, w.Self.Pos) && (near || auto) {
		switch {
		case mcstructure.TurnsRight(next, [3]float32{x, y + 3, z}):
			return "to face the right way it must be placed from above, so stand next to it and 1 or 2 blocks higher"
		case mcstructure.TurnsRight(next, [3]float32{x, y - 1, z}):
			return "to face the right way it must be placed from below, so stand under it"
		case near:
			return "to face the right way it must be placed from the side, so step back from it"
		}
	}
	if b.needsSupport(w, next) {
		if support == "" {
			return "it hangs free. Pick a Temporary support block, or put a block next to it"
		}
		return "it hangs free and there is no room for a support. Put a block next to it"
	}
	if near {
		return "the block it goes on is missing, or you stand in its place"
	}
	if auto {
		if from, wet := b.waterInTheWay(w, next.Pos); wet {
			return b.waterNeed(w, from)
		}
		if b.longWalk(w, next.Pos) {
			return fmt.Sprintf("it is a longer walk than the Travel limit allows (now %d). Walk closer, or raise it", b.job.Config.MaxTravel)
		}
	}
	if auto && next.Pos.Y > int32(math.Floor(float64(w.Self.Pos.Y()-EyeHeight)))+int32(b.reach.Value) {
		switch {
		case support == "":
			return "it is too high. Pick a Temporary support block so that AutoBuild can climb"
		case b.supportsUsed():
			return fmt.Sprintf("it is too high. Raise Maximum supports (now %d) so that AutoBuild can climb", b.job.Config.MaxScaffold)
		case b.climbLeft(w) == 0:
			return "it is too high, and there is no " + plainName(support) + " left to climb on"
		}
		what := fmt.Sprintf("it is too high, and there is no free ground close enough to climb from. Go up yourself, within %v blocks of it", b.reach.Value)
		if b.reach.Value < builderMaxReach {
			what += fmt.Sprintf(", or set Reach to %v", builderMaxReach)
		}
		return what
	}
	if auto {
		return "there is no way to walk there. Clear one, or walk closer yourself"
	}
	return "walk closer"
}

func (m *Manager) BuilderStatus() BuilderStatus {
	m.mu.Lock()
	defer m.mu.Unlock()
	b, ok := m.byID["autobuilder"].(*AutoBuilder)
	if !ok {
		return BuilderStatus{State: "unavailable"}
	}
	w := m.world
	out := BuilderStatus{State: "idle", Config: DefaultBuilderConfig(), Activity: b.activity, Player: m.liveStateLocked(),
		Materials: []mcstructure.MaterialSummary{}, Issues: []BuilderIssue{}, Events: slices.Clone(b.events)}
	if b.job != nil {
		out.State, out.Config = b.job.State, b.job.Config
		out.Scaffolds = len(b.job.Scaffolds)
		out.Returned = b.job.Returned
		out.Peeking = b.peeking
		if batch := b.job.Smelting; batch != nil {
			out.Smelting = batch.Remaining
		}
		if completed := b.job.CompletedAt; completed != nil {
			value := *completed
			out.CompletedAt = &value
		}
		out.Config.Storage = slices.Clone(out.Config.Storage)
		out.Config.Deposit = slices.Clone(out.Config.Deposit)
		out.Config.Foods = slices.Clone(out.Config.Foods)
		out.Config.Substitutions = maps.Clone(out.Config.Substitutions)
		if layer := out.Config.Layer; layer != nil {
			value := *layer
			out.Config.Layer = &value
		}
		if region := out.Config.Region; region != nil {
			value := *region
			out.Config.Region = &value
		}
		if region := out.Config.Gather; region != nil {
			value := *region
			out.Config.Gather = &value
		}
		if furnace := out.Config.Furnace; furnace != nil {
			value := *furnace
			out.Config.Furnace = &value
		}
		if bench := out.Config.Workbench; bench != nil {
			value := *bench
			out.Config.Workbench = &value
		}
	} else if b.Enabled() {
		out.State = b.mode.Value
	}
	if b.blueprint == nil {
		return out
	}
	stats := b.computeStats(w, w.Self.Pos)
	out.Name, out.Size, out.Origin, out.Layer = b.blueprint.Name, b.blueprint.Size, b.origin, b.activeLayer
	out.Total, out.Done, out.Remaining, out.Wrong, out.Unloaded, out.Ready = stats.total, stats.done, stats.remaining, stats.wrong, stats.unloaded, stats.readyInReach
	out.Placed, out.Unsupported, out.Skipped = b.placedCount, maps.Clone(b.blueprint.SkippedByName), len(b.skipCells)
	out.Dry = b.dry(w)
	out.Misplaced, out.UnloadedAir = b.terrainReport.extras, b.terrainReport.unloaded
	out.Materials = b.computeMaterialSummaries(w)
	boxed := boxedItems(w)
	for i := range out.Materials {
		out.Materials[i].Boxed = min(out.Materials[i].Missing, boxed[out.Materials[i].ItemName])
	}
	if b.job != nil && b.job.Config.Scaffold != "" {
		out.SupportHave = builderItemCount(w, b.job.Config.Scaffold) + boxed[b.job.Config.Scaffold]
	}
	if out.Activity == builderWaiting {
		if b.job != nil && b.job.Config.automatic() && b.idleAt < b.idleFrom+builderLookTicks {
			out.Activity = "Looking for the next spot"
		} else {
			out.Activity = b.waitReason(w, out.Materials)
		}
	}
	denominator := out.Total
	if b.job == nil || (b.job.Config.Layer == nil && b.job.Config.Region == nil) {
		denominator += b.blueprint.Skipped
	}
	if denominator > 0 {
		out.Accuracy = float64(out.Done) / float64(denominator)
	}
	if b.job != nil && b.job.Ticks >= 20 && out.Placed > 0 {
		out.Rate = float64(out.Placed) * 1200 / float64(b.job.Ticks)
		out.ETA = int(float64(out.Remaining) * 60 / out.Rate)
	}
	check := func(block mcstructure.PlacedBlock) {
		if !b.scoped(block) || b.skipCells[block.Pos] {
			return
		}
		cell, _, name := b.classifyWorldCell(w, block)
		kind := ""
		switch cell {
		case cellEmpty, cellNeedsMore:
			kind = "missing"
		case cellWrong:
			kind = "collision"
			if name == block.Name {
				kind = "orientation or state"
			}
		case cellUnloaded:
			kind = "unloaded"
		}
		if b.attempts[block.Pos] >= b.maxAttempts.Value && cell != cellDone {
			out.AttemptsExhausted++
			kind = "attempts exhausted"
		}
		if kind != "" && len(out.Issues) < 100 {
			out.Issues = append(out.Issues, BuilderIssue{Pos: block.Pos, Block: block.Name, Found: name, Kind: kind})
		}
	}
	for _, cell := range b.blueprint.Blocks {
		check(cell)
	}
	for _, cell := range b.blueprint.Linked {
		check(cell)
	}
	if len(out.Issues) < 100 {
		out.Issues = append(out.Issues, b.terrainReport.issues[:min(100-len(out.Issues), len(b.terrainReport.issues))]...)
	}
	return out
}
