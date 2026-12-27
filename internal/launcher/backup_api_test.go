package launcher

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"mcproxy/internal/config"
	"mcproxy/internal/hack"
	"mcproxy/internal/keybind"
	"mcproxy/internal/nav"
	"mcproxy/internal/proxy"
)

const backupOrigin = "http://127.0.0.1:8787"

// backupSetup is a launcher over a real proxy with real stores in a temp folder, no game running.
func backupSetup(t *testing.T) (http.Handler, *proxy.Proxy, string) {
	t.Helper()
	dir := t.TempDir()
	for name, text := range map[string]string{
		"config.json": `{"realm":"PlantedRealmName","token_cache":"token.json","auto_presets":{"realm:1":"night"}}`,
		"token.json":  `{"access_token":"PLANTED-TOKEN","refresh_token":"PLANTED-REFRESH","gamertag":"PlantedGamertag"}`,
		"macros.json": `{"macros":[{"name":"hi","trigger":{"type":"on_job_done","job":"tunnel"},"steps":[{"type":"chat","message":"done"}]}]}`,
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	profiles, err := config.OpenProfileStore(filepath.Join(dir, "profiles.json"))
	if err != nil {
		t.Fatal(err)
	}
	waypoints, err := nav.NewWaypointStore(filepath.Join(dir, "waypoints.json"))
	if err != nil {
		t.Fatal(err)
	}
	binds, err := keybind.Open(filepath.Join(dir, "binds.json"))
	if err != nil {
		t.Fatal(err)
	}
	p := &proxy.Proxy{}
	p.SetStores(profiles, waypoints)
	p.SetBinds(binds)
	p.SetDataDir(dir)
	p.SetHacksPath(filepath.Join(dir, "hacks.json"))
	p.SetConfigPath(filepath.Join(dir, "config.json"))
	p.SetAutoPresets(map[string]string{"realm:1": "night"})
	if _, err := waypoints.Add("realm:1", "Base", 1, 64, -5, 0); err != nil {
		t.Fatal(err)
	}
	if err := p.HackSet("fastmine", "level", "5"); err != nil {
		t.Fatal(err)
	}
	h, err := New("127.0.0.1:8787", 19135, &fixtureRealms{id: 1}, &fixtureDevice{}, p, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	return h, p, dir
}

func TestBackupDownloadRestoreAndUndo(t *testing.T) {
	h, p, dir := backupSetup(t)
	got := getReq(h, "/api/backup")
	if got.Code != http.StatusOK {
		t.Fatalf("GET: %d %s", got.Code, got.Body)
	}
	if cd := got.Header().Get("Content-Disposition"); !regexp.MustCompile(`^attachment; filename="mcproxy-backup-\d{4}-\d\d-\d\d\.json"$`).MatchString(cd) {
		t.Fatalf("Content-Disposition = %q", cd)
	}
	file := got.Body.String()
	for _, secret := range []string{"PLANTED", "Planted", "token"} {
		if strings.Contains(file, secret) {
			t.Fatalf("the backup holds %q:\n%s", secret, file)
		}
	}
	var doc map[string]json.RawMessage
	if err := json.Unmarshal([]byte(file), &doc); err != nil || string(doc["version"]) != "1" {
		t.Fatalf("backup version %s, err %v", doc["version"], err)
	}
	for _, part := range []string{"modules", "presets", "binds", "macros", "waypoints", "friends", "mutes", "profiles", "auto_presets"} {
		if doc[part] == nil {
			t.Errorf("no %s in the backup", part)
		}
	}

	// Change two things, restore one of them.
	if _, err := p.BindKey("treechop", "F4"); err != nil {
		t.Fatal(err)
	}
	if err := p.HackSet("fastmine", "level", "2"); err != nil {
		t.Fatal(err)
	}
	w := postJSON(h, "/api/backup", backupOrigin, `{"backup":`+file+`,"parts":["binds"]}`)
	if want := `{"ok":true,"restored":{"binds":5},"warnings":[]}`; w.Code != http.StatusOK || strings.TrimSpace(w.Body.String()) != want {
		t.Fatalf("restore binds: %d %s, want %s", w.Code, w.Body, want)
	}
	level := func() string {
		saved, err := hack.SavedModulesFile(filepath.Join(dir, "hacks.json"))
		if err != nil {
			t.Fatal(err)
		}
		return saved["fastmine"].Settings["level"]
	}
	if b, _, _ := p.Keybinds(); b.Keys["F8"] != "treechop" || b.Keys["F4"] != "" {
		t.Fatalf("binds after restore: %v", b.Keys)
	}
	if level() != "2" {
		t.Fatalf("a part that was not chosen changed: level=%s", level())
	}
	if w := postJSON(h, "/api/backup", backupOrigin, `{"backup":`+file+`}`); w.Code != http.StatusOK || level() != "5" {
		t.Fatalf("restore all: %d %s level=%s", w.Code, w.Body, level())
	}
	if w := postJSON(h, "/api/backup", backupOrigin, `{"action":"undo"}`); w.Code != http.StatusOK || level() != "2" {
		t.Fatalf("undo: %d %s level=%s", w.Code, w.Body, level())
	}
}

func TestBackupRefusesBadRequestsWithoutChangingAnything(t *testing.T) {
	h, p, dir := backupSetup(t)
	before := getReq(h, "/api/backup").Body.String()
	big := `{"backup":{"version":1,"friends":["` + strings.Repeat("a", maxBackupBytes) + `"]}}`
	for name, tc := range map[string]struct {
		origin, body string
		code         int
		says         string
	}{
		"foreign site":     {"https://evil.example", `{"action":"undo"}`, 403, "local address"},
		"not json":         {backupOrigin, `nope`, 400, "Invalid backup request."},
		"unknown field":    {backupOrigin, `{"action":"undo","force":true}`, 400, "Invalid backup request."},
		"unknown action":   {backupOrigin, `{"action":"wipe"}`, 400, "Action must be undo"},
		"nothing chosen":   {backupOrigin, `{}`, 400, "Choose a backup file."},
		"undo with backup": {backupOrigin, `{"action":"undo","backup":{"version":1}}`, 400, "Undo takes no backup"},
		"no undo yet":      {backupOrigin, `{"action":"undo"}`, 404, "There is no restore to undo."},
		"too large":        {backupOrigin, big, 413, "too large"},
		"no parts":         {backupOrigin, `{"backup":{"version":1,"friends":[]},"parts":[]}`, 400, "at least one part"},
		"other file":       {backupOrigin, `{"backup":{"macros":[]}}`, 400, "not an mcproxy backup"},
		"not an object":    {backupOrigin, `{"backup":[1]}`, 400, "not an mcproxy backup"},
		"newer version":    {backupOrigin, `{"backup":{"version":2,"hats":1}}`, 400, "newer version of mcproxy"},
		"smuggled key":     {backupOrigin, `{"backup":{"version":1,"access_token":"x"}}`, 400, "access_token"},
		"empty":            {backupOrigin, `{"backup":{"version":1}}`, 400, "nothing to restore"},
		"unknown part":     {backupOrigin, `{"backup":{"version":1,"friends":[]},"parts":["hats"]}`, 400, `no part called "hats"`},
		"absent part":      {backupOrigin, `{"backup":{"version":1,"friends":[]},"parts":["macros"]}`, 400, "holds no macros"},
		"bad last part":    {backupOrigin, `{"backup":{"version":1,"friends":["Alex"],"binds":{"keys":{}},"profiles":{"realm:1":{"xray_preset":"moon"}}}}`, 400, "moon"},
	} {
		w := postJSON(h, "/api/backup", tc.origin, tc.body)
		if w.Code != tc.code || !strings.Contains(w.Body.String(), strings.ReplaceAll(tc.says, `"`, `\"`)) {
			t.Errorf("%s: %d %.300s, want %d with %q", name, w.Code, w.Body, tc.code, tc.says)
		}
	}
	req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8787/api/backup", strings.NewReader(`{"action":"undo"}`))
	req.Header.Set("Origin", backupOrigin)
	req.Header.Set("Content-Type", "text/plain")
	w := httptest.NewRecorder()
	if h.ServeHTTP(w, req); w.Code != http.StatusUnsupportedMediaType {
		t.Errorf("text/plain: %d, want 415", w.Code)
	}
	req = httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8787/api/backup", nil)
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	w = httptest.NewRecorder()
	if h.ServeHTTP(w, req); w.Code != http.StatusForbidden {
		t.Errorf("another site read the backup: %d", w.Code)
	}

	created := regexp.MustCompile(`"created_at": "[^"]*"`)
	if after := getReq(h, "/api/backup").Body.String(); created.ReplaceAllString(after, "") != created.ReplaceAllString(before, "") {
		t.Fatalf("a refused request changed something:\n%s\nwas\n%s", after, before)
	}
	if _, err := os.Stat(filepath.Join(dir, "backup-undo.json")); !os.IsNotExist(err) {
		t.Fatalf("a refused request left an undo copy: %v", err)
	}
	if b, _, _ := p.Keybinds(); len(b.Keys) != 5 {
		t.Fatalf("binds = %v", b.Keys)
	}
}

func TestBackupNeedsTheRunningProxy(t *testing.T) {
	h, err := New("127.0.0.1:8787", 19135, &fixtureRealms{id: 1}, &fixtureDevice{}, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if w := getReq(h, "/api/backup"); w.Code != http.StatusServiceUnavailable {
		t.Fatalf("GET: %d", w.Code)
	}
	if w := postJSON(h, "/api/backup", backupOrigin, `{"action":"undo"}`); w.Code != http.StatusServiceUnavailable {
		t.Fatalf("POST: %d", w.Code)
	}
}
