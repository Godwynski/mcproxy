package launcher

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"log/slog"
	"maps"
	"mime"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"mcproxy/internal/mcstructure"
	"mcproxy/internal/proxy"
	"mcproxy/internal/worldmap"

	"github.com/sandertv/gophertunnel/minecraft"
	"github.com/sandertv/gophertunnel/minecraft/nbt"
	"github.com/sandertv/gophertunnel/minecraft/protocol/login"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

const (
	autoBuildTestHost   = "127.0.0.1:8787"
	autoBuildTestOrigin = "http://" + autoBuildTestHost
	autoBuildTestTarget = "server:autobuild-fixture"
	autoBuildUploadType = "application/octet-stream"
	autoBuildActionPath = "/api/autobuild/action"
)

func autoBuildTestProxy(t *testing.T, dir string, target proxy.Target) *proxy.Proxy {
	t.Helper()
	p, err := proxy.Listen("127.0.0.1:0", target, nil, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := p.Shutdown(ctx); err != nil {
			t.Errorf("stop test proxy: %v", err)
		}
	})
	p.SetDataDir(dir)
	p.SetAutoReconnect(false)
	return p
}

func autoBuildTestHandler(t *testing.T, p *proxy.Proxy) http.Handler {
	t.Helper()
	h, err := New(autoBuildTestHost, 19135, NoRealms{}, nil, p, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func autoBuildTestPost(path, contentType string, body io.Reader) *http.Request {
	r := httptest.NewRequest(http.MethodPost, autoBuildTestOrigin+path, body)
	r.Header.Set("Origin", autoBuildTestOrigin)
	r.Header.Set("Content-Type", contentType)
	return r
}

func serveAutoBuildTestRequest(h http.Handler, r *http.Request) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func checkAutoBuildJSON(t *testing.T, w *httptest.ResponseRecorder, status int, out any) {
	t.Helper()
	if w.Code != status {
		t.Fatalf("status = %d, want %d (%s)", w.Code, status, w.Body.String())
	}
	if err := json.Unmarshal(w.Body.Bytes(), out); err != nil {
		t.Fatalf("decode response: %v (%s)", err, w.Body.String())
	}
}

func checkAutoBuildError(t *testing.T, w *httptest.ResponseRecorder, status int, part string) {
	t.Helper()
	var response struct {
		Error string `json:"error"`
	}
	checkAutoBuildJSON(t, w, status, &response)
	if response.Error == "" || !strings.Contains(response.Error, part) {
		t.Fatalf("error = %q, want text containing %q", response.Error, part)
	}
}

func autoBuildTestStructure(t *testing.T, size [3]int32, indices ...[]int32) []byte {
	t.Helper()
	raw, err := nbt.MarshalEncoding(map[string]any{
		"format_version":         int32(1),
		"size":                   size[:],
		"structure_world_origin": []int32{10, 64, -20},
		"structure": map[string]any{
			"block_indices": indices,
			"palette": map[string]any{"default": map[string]any{
				"block_palette": []map[string]any{
					{"name": "minecraft:stone"},
					{"name": "minecraft:dirt"},
					{"name": "minecraft:barrier"},
					{"name": "minecraft:red_candle_cake", "states": map[string]any{"lit": uint8(0)}},
					{"name": "minecraft:water", "states": map[string]any{"liquid_depth": int32(0)}},
					{"name": "minecraft:lava", "states": map[string]any{"liquid_depth": int32(0)}},
					{"name": "minecraft:oak_fence"},
				},
			}},
		},
	}, nbt.LittleEndian)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func autoBuildTestFixture(t *testing.T) []byte {
	t.Helper()
	return autoBuildTestStructure(t, [3]int32{3, 2, 2}, []int32{
		0, -1, -1, 2,
		-1, -1, 1, -1,
		-1, -1, -1, 0,
	})
}

func importAutoBuildTestStructure(t *testing.T, h http.Handler, name string, raw []byte) mcstructure.LibraryEntry {
	t.Helper()
	r := autoBuildTestPost("/api/autobuild/import?name="+url.QueryEscape(name), autoBuildUploadType, bytes.NewReader(raw))
	var entry mcstructure.LibraryEntry
	checkAutoBuildJSON(t, serveAutoBuildTestRequest(h, r), http.StatusCreated, &entry)
	return entry
}

func autoBuildTestLibrary(t *testing.T, h http.Handler) []mcstructure.LibraryEntry {
	t.Helper()
	var entries []mcstructure.LibraryEntry
	checkAutoBuildJSON(t, getReq(h, "/api/autobuild/structures"), http.StatusOK, &entries)
	if entries == nil {
		t.Fatal("expected the library to be a JSON array")
	}
	return entries
}

func TestAutoBuildLibraryWorksWithoutPlayer(t *testing.T) {
	dir := t.TempDir()
	target := proxy.Target{ID: autoBuildTestTarget}
	h := autoBuildTestHandler(t, autoBuildTestProxy(t, dir, target))
	page := getReq(h, "/autobuild")
	mediaType, _, _ := mime.ParseMediaType(page.Header().Get("Content-Type"))
	if page.Code != http.StatusOK || mediaType != "text/html" || !strings.Contains(page.Body.String(), `data-job="build"`) {
		t.Fatalf("open AutoBuild page: status %d, media type %q", page.Code, mediaType)
	}
	var offline proxy.AutoBuildView
	checkAutoBuildJSON(t, getReq(h, "/api/autobuild"), http.StatusOK, &offline)
	if offline.TargetID != target.ID || offline.Session != "" || offline.Build != nil ||
		offline.Reason != proxy.ErrNotInGame.Error() || offline.Defaults.Mode != "semi" || offline.Defaults.AutoResume {
		t.Fatalf("unexpected offline status: %+v", offline)
	}
	if entries := autoBuildTestLibrary(t, h); len(entries) != 0 {
		t.Fatalf("new library = %+v, want empty", entries)
	}

	raw := autoBuildTestFixture(t)
	digest := sha256.Sum256(raw)
	want := mcstructure.LibraryEntry{
		ID: hex.EncodeToString(digest[:]), Name: "Fixture wall.mcstructure", Size: [3]int32{3, 2, 2}, Blocks: 4,
	}
	if got := importAutoBuildTestStructure(t, h, want.Name, raw); got != want {
		t.Fatalf("import = %+v, want %+v", got, want)
	}
	if got := importAutoBuildTestStructure(t, h, "Renamed copy.mcstructure", raw); got != want {
		t.Fatalf("duplicate = %+v, want original entry %+v", got, want)
	}

	reopened := autoBuildTestHandler(t, autoBuildTestProxy(t, dir, target))
	if entries := autoBuildTestLibrary(t, reopened); !slices.Equal(entries, []mcstructure.LibraryEntry{want}) {
		t.Fatalf("persisted library = %+v, want one entry %+v", entries, want)
	}
	valid := postJSON(h, autoBuildActionPath, autoBuildTestOrigin, `{"target_id":"server:autobuild-fixture","session":"unknown","action":"start"}`)
	checkAutoBuildError(t, valid, http.StatusConflict, proxy.ErrNotInGame.Error())
	checkAutoBuildError(t, getReq(h, "/api/autobuild/storage"), http.StatusConflict, proxy.ErrNotInGame.Error())
}

func TestAutoBuildRejectsInvalidImports(t *testing.T) {
	h := autoBuildTestHandler(t, autoBuildTestProxy(t, t.TempDir(), proxy.Target{ID: autoBuildTestTarget}))
	raw := autoBuildTestFixture(t)
	for _, test := range []struct {
		name, fileName, errorText string
		body                      []byte
	}{
		{"parent path", "../escape.mcstructure", "without a path", raw},
		{"Windows parent path", `..\escape.mcstructure`, "without a path", raw},
		{"wrong extension", "wall.txt", "without a path", raw},
		{"truncated NBT", "bad.mcstructure", "mcstructure:", raw[:6]},
		{"empty file", "empty.mcstructure", "empty data", nil},
	} {
		t.Run(test.name, func(t *testing.T) {
			r := autoBuildTestPost("/api/autobuild/import?name="+url.QueryEscape(test.fileName), autoBuildUploadType, bytes.NewReader(test.body))
			checkAutoBuildError(t, serveAutoBuildTestRequest(h, r), http.StatusBadRequest, test.errorText)
		})
	}
	t.Run("body exceeds limit", func(t *testing.T) {
		r := autoBuildTestPost("/api/autobuild/import?name=large.mcstructure", autoBuildUploadType, bytes.NewReader(make([]byte, mcstructure.UploadLimit+1)))
		checkAutoBuildError(t, serveAutoBuildTestRequest(h, r), http.StatusRequestEntityTooLarge, "24 MiB")
	})
	if entries := autoBuildTestLibrary(t, h); len(entries) != 0 {
		t.Fatalf("rejected imports left library entries: %+v", entries)
	}
}

func TestAutoBuildPreviewTransformsAndFiltersLayer(t *testing.T) {
	h := autoBuildTestHandler(t, autoBuildTestProxy(t, t.TempDir(), proxy.Target{ID: autoBuildTestTarget}))
	entry := importAutoBuildTestStructure(t, h, "Wall.mcstructure", autoBuildTestFixture(t))
	previewPath := "/api/autobuild/preview?id=" + entry.ID
	stoneLow := builderPreviewCell{Pos: mcstructure.Pos{X: 1, Y: 0, Z: 2}, Name: "minecraft:stone"}
	dirt := builderPreviewCell{Pos: mcstructure.Pos{X: 1, Y: 1, Z: 1}, Name: "minecraft:dirt"}
	stoneHigh := builderPreviewCell{Pos: mcstructure.Pos{X: 0, Y: 1, Z: 0}, Name: "minecraft:stone"}

	for _, test := range []struct {
		name, layer string
		cells       []builderPreviewCell
		materials   []mcstructure.MaterialSummary
	}{
		{"all layers", "-1", []builderPreviewCell{stoneLow, dirt, stoneHigh}, []mcstructure.MaterialSummary{
			{ItemName: "minecraft:dirt", Needed: 1, Missing: 1, StackSize: 64}, {ItemName: "minecraft:stone", Needed: 2, Missing: 2, StackSize: 64},
		}},
		{"lowest layer", "0", []builderPreviewCell{stoneLow}, []mcstructure.MaterialSummary{
			{ItemName: "minecraft:stone", Needed: 1, Missing: 1, StackSize: 64},
		}},
		{"highest layer", "1", []builderPreviewCell{dirt, stoneHigh}, []mcstructure.MaterialSummary{
			{ItemName: "minecraft:dirt", Needed: 1, Missing: 1, StackSize: 64}, {ItemName: "minecraft:stone", Needed: 1, Missing: 1, StackSize: 64},
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			var got builderPreview
			checkAutoBuildJSON(t, getReq(h, previewPath+"&rotation=90&mirror=x&layer="+test.layer), http.StatusOK, &got)
			if got.Entry != entry || got.Size != [3]int32{2, 2, 3} || got.SourceOrigin != [3]int32{10, 64, -20} ||
				got.Count != len(test.cells) || !slices.Equal(got.Cells, test.cells) ||
				!slices.Equal(got.Materials, test.materials) || got.Unsupported["minecraft:barrier"] != 1 {
				t.Fatalf("preview = %+v, want cells %+v and materials %+v", got, test.cells, test.materials)
			}
		})
	}
	t.Run("one colour per shown block, same as the map", func(t *testing.T) {
		var got builderPreview
		checkAutoBuildJSON(t, getReq(h, previewPath+"&layer=0"), http.StatusOK, &got)
		stone := worldmap.BlockColor("minecraft:stone")
		if len(got.Colors) != 1 || got.Colors["minecraft:stone"] != [3]uint8{stone.R, stone.G, stone.B} {
			t.Fatalf("colours = %v, want only stone as %v", got.Colors, stone)
		}
	})
	t.Run("selected section", func(t *testing.T) {
		var got builderPreview
		checkAutoBuildJSON(t, getReq(h, previewPath+"&rotation=90&mirror=x&min=1,0,0&max=1,1,1"), http.StatusOK, &got)
		if got.Count != 1 || !slices.Equal(got.Cells, []builderPreviewCell{dirt}) ||
			!slices.Equal(got.Materials, []mcstructure.MaterialSummary{{ItemName: "minecraft:dirt", Needed: 1, Missing: 1, StackSize: 64}}) {
			t.Fatalf("section preview included cells outside the selection: %+v", got)
		}
	})
	for _, test := range []struct {
		name, path, errorText string
	}{
		{"invalid rotation", previewPath + "&rotation=45", "valid rotation"},
		{"invalid mirror", previewPath + "&mirror=y", "valid rotation and mirror"},
		{"noninteger layer", previewPath + "&layer=one", "preview coordinates"},
		{"layer below bounds", previewPath + "&layer=-2", "within the structure"},
		{"layer above bounds", previewPath + "&layer=2", "within the structure"},
		{"reversed section", previewPath + "&min=1,0,0&max=0,1,0", "ordered region bounds"},
		{"section outside structure", previewPath + "&min=0,0,0&max=20,1,0", "ordered region bounds"},
		{"path traversal identifier", "/api/autobuild/preview?id=" + url.QueryEscape("../escape"), "invalid structure identifier"},
	} {
		t.Run(test.name, func(t *testing.T) {
			checkAutoBuildError(t, getReq(h, test.path), http.StatusBadRequest, test.errorText)
		})
	}
}

func TestAutoBuildPreviewSamplesWithoutReducingMaterialCounts(t *testing.T) {
	h := autoBuildTestHandler(t, autoBuildTestProxy(t, t.TempDir(), proxy.Target{ID: autoBuildTestTarget}))
	const count = 12_001
	raw := autoBuildTestStructure(t, [3]int32{count, 1, 1}, make([]int32, count))
	entry := importAutoBuildTestStructure(t, h, "Large wall.mcstructure", raw)
	var got builderPreview
	checkAutoBuildJSON(t, getReq(h, "/api/autobuild/preview?id="+entry.ID), http.StatusOK, &got)
	want := []mcstructure.MaterialSummary{{ItemName: "minecraft:stone", Needed: count, Missing: count, StackSize: 64}}
	if got.Count != count || len(got.Cells) == 0 || len(got.Cells) > 12_000 || !slices.Equal(got.Materials, want) {
		t.Fatalf("preview count = %d, returned cells = %d, materials = %+v", got.Count, len(got.Cells), got.Materials)
	}
}

func TestAutoBuildPreviewCountsTheCandleOnACake(t *testing.T) {
	h := autoBuildTestHandler(t, autoBuildTestProxy(t, t.TempDir(), proxy.Target{ID: autoBuildTestTarget}))
	entry := importAutoBuildTestStructure(t, h, "Party.mcstructure", autoBuildTestStructure(t, [3]int32{3, 1, 1}, []int32{3, 0, 3}))
	var got builderPreview
	checkAutoBuildJSON(t, getReq(h, "/api/autobuild/preview?id="+entry.ID), http.StatusOK, &got)
	needs := map[string]int{}
	for _, m := range got.Materials {
		needs[m.ItemName] = m.Needed
	}
	if want := map[string]int{"minecraft:cake": 2, "minecraft:red_candle": 2, "minecraft:stone": 1}; got.Count != 3 || !maps.Equal(needs, want) {
		t.Fatalf("%d blocks need %v, want %v", got.Count, needs, want)
	}
}

func TestAutoBuildPreviewCountsBuckets(t *testing.T) {
	h := autoBuildTestHandler(t, autoBuildTestProxy(t, t.TempDir(), proxy.Target{ID: autoBuildTestTarget}))
	entry := importAutoBuildTestStructure(t, h, "Pool.mcstructure", autoBuildTestStructure(t, [3]int32{7, 1, 1}, []int32{0, 4, 4, 4, 4, 0, 5}))
	for query, want := range map[string]struct{ needs, left map[string]int }{
		"":               {map[string]int{"minecraft:stone": 2}, map[string]int{"minecraft:water": 4, "minecraft:lava": 1}},
		"&fluids=all":    {map[string]int{"minecraft:stone": 2, "minecraft:water_bucket": 3, "minecraft:lava_bucket": 1}, map[string]int{}},
		"&fluids=nether": {map[string]int{"minecraft:stone": 2, "minecraft:lava_bucket": 1}, map[string]int{"water in the Nether": 4}},
	} {
		var got builderPreview
		checkAutoBuildJSON(t, getReq(h, "/api/autobuild/preview?id="+entry.ID+query), http.StatusOK, &got)
		needs := map[string]int{}
		for _, m := range got.Materials {
			needs[m.ItemName] = m.Needed
		}
		if !maps.Equal(needs, want.needs) || !maps.Equal(got.Unsupported, want.left) {
			t.Errorf("%q: needs %v, leaves %v, want %v", query, needs, got.Unsupported, want)
		}
	}
}

func TestAutoBuildPreviewCountsWaterloggedBlocks(t *testing.T) {
	h := autoBuildTestHandler(t, autoBuildTestProxy(t, t.TempDir(), proxy.Target{ID: autoBuildTestTarget}))
	entry := importAutoBuildTestStructure(t, h, "Pier.mcstructure", autoBuildTestStructure(t, [3]int32{4, 1, 1}, []int32{0, 6, 4, 6}, []int32{-1, 4, -1, 4}))
	for query, want := range map[string]struct {
		buckets int
		left    map[string]int
	}{
		"":               {0, map[string]int{"minecraft:water": 1, "waterlogged": 2}},
		"&fluids=all":    {3, map[string]int{}},
		"&fluids=nether": {0, map[string]int{"water in the Nether": 3}},
	} {
		var got builderPreview
		checkAutoBuildJSON(t, getReq(h, "/api/autobuild/preview?id="+entry.ID+query), http.StatusOK, &got)
		needs := map[string]int{}
		for _, m := range got.Materials {
			needs[m.ItemName] = m.Needed
		}
		if needs["minecraft:oak_fence"] != 2 || needs["minecraft:water_bucket"] != want.buckets || !maps.Equal(got.Unsupported, want.left) {
			t.Errorf("%q: needs %v, leaves %v, want %+v", query, needs, got.Unsupported, want)
		}
	}
}

func TestAutoBuildWritesRequireLocalOriginAndMediaType(t *testing.T) {
	h := autoBuildTestHandler(t, autoBuildTestProxy(t, t.TempDir(), proxy.Target{ID: autoBuildTestTarget}))
	for _, endpoint := range []struct {
		name, path, mediaType, wrongMediaType string
		body                                  []byte
	}{
		{"import", "/api/autobuild/import?name=wall.mcstructure", autoBuildUploadType, "application/json", autoBuildTestFixture(t)},
		{"action", autoBuildActionPath, "application/json", autoBuildUploadType, []byte(`{"action":"start"}`)},
	} {
		t.Run(endpoint.name, func(t *testing.T) {
			for _, test := range []struct {
				name, host, origin, mediaType, errorText string
				status                                   int
			}{
				{"foreign Origin", autoBuildTestHost, "https://example.test", endpoint.mediaType, "local address", http.StatusForbidden},
				{"missing Origin", autoBuildTestHost, "", endpoint.mediaType, "local address", http.StatusForbidden},
				{"foreign Host", "example.test:8787", "http://example.test:8787", endpoint.mediaType, "local address", http.StatusForbidden},
				{"wrong port", "127.0.0.1:8788", "http://127.0.0.1:8788", endpoint.mediaType, "local address", http.StatusForbidden},
				{"wrong media type", autoBuildTestHost, autoBuildTestOrigin, endpoint.wrongMediaType, endpoint.mediaType, http.StatusUnsupportedMediaType},
			} {
				t.Run(test.name, func(t *testing.T) {
					r := autoBuildTestPost(endpoint.path, test.mediaType, bytes.NewReader(endpoint.body))
					r.Host = test.host
					r.Header.Set("Origin", test.origin)
					checkAutoBuildError(t, serveAutoBuildTestRequest(h, r), test.status, test.errorText)
				})
			}
		})
	}
	if entries := autoBuildTestLibrary(t, h); len(entries) != 0 {
		t.Fatalf("rejected writes left library entries: %+v", entries)
	}
}

func TestAutoBuildRejectsInvalidCommandJSON(t *testing.T) {
	h := autoBuildTestHandler(t, autoBuildTestProxy(t, t.TempDir(), proxy.Target{ID: autoBuildTestTarget}))
	for _, test := range []struct {
		name, body string
	}{
		{"malformed", `{"action":`},
		{"unknown field", `{"action":"start","unknown":true}`},
		{"multiple values", `{"action":"start"} {"action":"pause"}`},
		{"body exceeds limit", `{"action":"` + strings.Repeat("x", 16<<10) + `"}`},
	} {
		t.Run(test.name, func(t *testing.T) {
			w := postJSON(h, autoBuildActionPath, autoBuildTestOrigin, test.body)
			checkAutoBuildError(t, w, http.StatusBadRequest, "Invalid AutoBuild command")
		})
	}
}

func connectAutoBuildTestPlayer(t *testing.T, targetID string) http.Handler {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	upstream, err := (minecraft.ListenConfig{AuthenticationDisabled: true}).Listen("raknet", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = upstream.Close() })
	started := make(chan error, 1)
	go func() {
		c, err := upstream.Accept()
		if err == nil {
			err = c.(*minecraft.Conn).StartGameContext(ctx, minecraft.GameData{
				PlayerGameMode: packet.GameTypeSurvival, UseBlockNetworkIDHashes: true,
			})
		}
		started <- err
	}()
	p := autoBuildTestProxy(t, t.TempDir(), proxy.Target{
		ID: targetID, Name: "Loopback fixture",
		Resolve: func(context.Context) (minecraft.Network, string, error) {
			return minecraft.RakNet{}, upstream.Addr().String(), nil
		},
	})
	go p.Serve()
	dialer := minecraft.Dialer{IdentityData: login.IdentityData{DisplayName: "LauncherTester"}}
	client, err := dialer.DialContext(ctx, "raknet", p.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = client.Close() })
	if err := client.DoSpawnContext(ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-started:
		if err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatalf("upstream did not spawn player: %v", ctx.Err())
	}
	poll := time.NewTicker(10 * time.Millisecond)
	defer poll.Stop()
	for p.ActiveSessions() != 1 {
		select {
		case <-poll.C:
		case <-ctx.Done():
			t.Fatalf("proxy did not register player session: %v", ctx.Err())
		}
	}
	return autoBuildTestHandler(t, p)
}

func TestAutoBuildActionsRequireAuthorizedCurrentSession(t *testing.T) {
	t.Run("connected player without stable target", func(t *testing.T) {
		h := connectAutoBuildTestPlayer(t, "")
		var view proxy.AutoBuildView
		checkAutoBuildJSON(t, getReq(h, "/api/autobuild"), http.StatusOK, &view)
		if view.Session != "" || view.Build != nil || view.Reason != proxy.ErrAutoBuildDenied.Error() {
			t.Fatalf("unauthorized player received job data: %+v", view)
		}
		w := postJSON(h, autoBuildActionPath, autoBuildTestOrigin, `{"action":"start"}`)
		checkAutoBuildError(t, w, http.StatusForbidden, proxy.ErrAutoBuildDenied.Error())
	})
	t.Run("current player configures starts and pauses", func(t *testing.T) {
		h := connectAutoBuildTestPlayer(t, autoBuildTestTarget)
		entry := importAutoBuildTestStructure(t, h, "Wall.mcstructure", autoBuildTestFixture(t))
		var view proxy.AutoBuildView
		checkAutoBuildJSON(t, getReq(h, "/api/autobuild"), http.StatusOK, &view)
		if view.TargetID != autoBuildTestTarget || view.Session == "" || view.Build == nil || view.Reason != "" {
			t.Fatalf("authorized player did not receive a session: %+v", view)
		}
		send := func(command proxy.AutoBuildRequest) *httptest.ResponseRecorder {
			raw, err := json.Marshal(command)
			if err != nil {
				t.Fatal(err)
			}
			return postJSON(h, autoBuildActionPath, autoBuildTestOrigin, string(raw))
		}
		config := view.Defaults
		config.StructureID = entry.ID
		config.Anchor = mcstructure.Pos{X: 20, Y: 64, Z: -8}
		command := proxy.AutoBuildRequest{TargetID: view.TargetID, Session: view.Session}
		command.Action, command.Config = "configure", &config
		var ready proxy.AutoBuildView
		checkAutoBuildJSON(t, send(command), http.StatusOK, &ready)
		if ready.Build == nil || ready.Build.State != "ready" || ready.Build.Total != 3 ||
			ready.Build.Name != entry.Name || ready.Build.Origin != config.Anchor {
			t.Fatalf("configured job = %+v, want ready job for %q at %+v", ready.Build, entry.Name, config.Anchor)
		}
		command.Action, command.Config = "start", nil
		stale := command
		stale.TargetID = "server:previous-world"
		checkAutoBuildError(t, send(stale), http.StatusConflict, proxy.ErrAutoBuildSessionChanged.Error())
		stale = command
		stale.Session = "previous-session"
		checkAutoBuildError(t, send(stale), http.StatusConflict, proxy.ErrAutoBuildSessionChanged.Error())
		var unchanged proxy.AutoBuildView
		checkAutoBuildJSON(t, getReq(h, "/api/autobuild"), http.StatusOK, &unchanged)
		if unchanged.Build == nil || unchanged.Build.State != "ready" {
			t.Fatalf("stale requests changed job state: %+v", unchanged.Build)
		}

		for _, step := range []struct{ action, state string }{{"start", "running"}, {"pause", "paused"}} {
			command.Action = step.action
			var got proxy.AutoBuildView
			checkAutoBuildJSON(t, send(command), http.StatusOK, &got)
			if got.Build == nil || got.Build.State != step.state || got.Session != command.Session {
				t.Fatalf("%s returned session %q and job %+v, want state %q", step.action, got.Session, got.Build, step.state)
			}
		}

		// Live set_filter updates FilterBlock without stopping/reconfiguring the job.
		filter := "stone"
		filterCmd := proxy.AutoBuildRequest{
			TargetID: view.TargetID,
			Session:  view.Session,
		}
		filterCmd.Action = "set_filter"
		filterCmd.FilterBlock = &filter
		var filtered proxy.AutoBuildView
		checkAutoBuildJSON(t, send(filterCmd), http.StatusOK, &filtered)
		if filtered.Build == nil || filtered.Build.Config.FilterBlock != "minecraft:stone" {
			t.Fatalf("set_filter did not normalize/apply FilterBlock: %+v", filtered.Build)
		}
	})
}
