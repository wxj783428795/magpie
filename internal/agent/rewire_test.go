package agent

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yetone/magpie/internal/edit"
	"github.com/yetone/magpie/internal/gateway"
	"github.com/yetone/magpie/internal/settings"
)

// setPort is Settings' gateway port set to p, as the Settings page saves it.
func setPort(t *testing.T, p int) {
	t.Helper()
	s := settings.Load()
	s.Port = p
	if err := settings.Save(s); err != nil {
		t.Fatal(err)
	}
}

// filesWith are the files under home holding s.
func filesWith(home, s string) []string {
	var out []string
	filepath.WalkDir(home, func(p string, e os.DirEntry, err error) error {
		if err != nil || e.IsDir() {
			return nil
		}
		if b, _ := os.ReadFile(p); strings.Contains(string(b), s) {
			out = append(out, p)
		}
		return nil
	})
	return out
}

func wiredAgents(t *testing.T, https bool) (string, *fakeAlma, *fakeShelley, []*Agent) {
	t.Helper()
	t.Setenv("MAGPIE_ADDR", "")
	home, _ := codexHome(t, "", "")
	managed := claudeManaged
	claudeManaged = func() string { return filepath.Join(home, "managed-settings.json") }
	t.Cleanup(func() { claudeManaged = managed })
	// Air starts OpenCode: one installed, not this computer's (#8984)
	oc := filepath.Join(home, ".opencode", "bin", "opencode")
	writeFile(t, oc, "#!/bin/sh\n")
	airOpenCodeAt(t, home, oc)
	almaApp := startAlma(t)
	shelleyApp := startShelley(t)
	os.MkdirAll(filepath.Join(home, ".hanako", "agents", "hana"), 0o755)
	os.WriteFile(filepath.Join(home, ".hanako", "agents", "hana", "config.yaml"), []byte("agent:\n  name: Hana\n"), 0o644)
	// Craft Agents, once it has run and saved its config
	craftFixture(t, home)
	// AstrBot is connected once it has written its settings
	os.MkdirAll(filepath.Join(home, ".astrbot", "data"), 0o755)
	os.WriteFile(filepath.Join(home, ".astrbot", "data", "cmd_config.json"), []byte(astrbotConfig), 0o644)
	// QwenPaw, once it has written its agents' settings
	qwenpawFixture(t, home)
	// Open DeepTutor, once it has made its model catalog
	deeptutorFixture(t, home)
	setPort(t, 3591)
	if err := settings.SetHTTPS(https); err != nil {
		t.Fatal(err)
	}
	if gateway.URL() != "http://127.0.0.1:3591" {
		t.Fatalf("Settings' port isn't the gateway's: %s", gateway.URL())
	}
	var wired []*Agent
	for _, a := range All() {
		// as TestDriftUnwiredEveryAgent: agy's gateway is in the command
		// that starts it, and a WSL agent's files are beyond the sandbox
		if a.Check == nil || a.Launch != nil || a.WSL != "" {
			continue
		}
		if a.Native != nil {
			if err := a.Connect(); err != nil {
				t.Fatal(err)
			}
			wired = append(wired, a)
			continue
		}
		var key, want string
		for _, g := range a.Fields {
			if g.Options == nil { // a text setting (Codex's account name)
				continue
			}
			for _, o := range g.Options(a.Values()) {
				if want == "" && (o.Ref == "fake/m1" || o.Value == magpieID) {
					key, want = g.Key, o.Value
				}
			}
		}
		if want == "" {
			t.Fatalf("%s: no field takes magpie's models", a.ID)
		}
		if err := a.Apply(key, want); err != nil {
			t.Fatalf("%s: %v", a.ID, err)
		}
		wired = append(wired, a)
	}
	return home, almaApp, shelleyApp, wired
}

// The gateway's port set in Settings (Magic_zero on Discord) moves every
// agent magpie connected: each one's config is written with the gateway's
// URL on the new port, none keeps the old one, and each is still connected
// with nothing off.
func TestPortMovesEveryAgent(t *testing.T) {
	home, almaApp, shelleyApp, wired := wiredAgents(t, false)
	if len(filesWith(home, "127.0.0.1:3591")) == 0 {
		t.Fatal("no agent's config has the gateway's URL")
	}
	on := OnGateway()
	for _, a := range wired {
		if !containsAgent(on, a.ID) {
			t.Errorf("%s is connected but not on the gateway: %+v", a.ID, a.Drift())
		}
	}

	setPort(t, 3592)
	moved, err := Rewire(on)
	if err != nil {
		t.Fatal(err)
	}
	// OpenChamber reads OpenCode's config, which moves with OpenCode
	if len(moved) < len(wired)-1 {
		t.Errorf("moved %d of %d: %v", len(moved), len(wired), moved)
	}
	if left := filesWith(home, "127.0.0.1:3591"); len(left) > 0 {
		t.Errorf("still on the old port: %v", left)
	}
	if almaApp.repoint("127.0.0.1:3591", "127.0.0.1:3591") > 0 {
		t.Error("Alma still has the old port")
	}
	if shelleyApp.repoint("127.0.0.1:3591", "127.0.0.1:3591") > 0 {
		t.Error("Shelley still has the old port")
	}
	for _, a := range wired {
		if !a.Wired() {
			t.Errorf("%s isn't connected after the move", a.ID)
		}
		if d := a.Drift(); d != nil {
			t.Errorf("%s is off after the move: %+v", a.ID, d)
		}
	}
}

func containsAgent(as []*Agent, id string) bool {
	for _, a := range as {
		if a.ID == id {
			return true
		}
	}
	return false
}

// Codex signed in with ChatGPT is joined to magpie beside its own models:
// the move writes its base URL on the new port and keeps the model it was
// on, rather than putting it on one of magpie's.
func TestPortMovesJoinedCodex(t *testing.T) {
	t.Setenv("MAGPIE_ADDR", "")
	home, read := codexHome(t, `{"auth_mode":"chatgpt","tokens":{"access_token":"at","refresh_token":"rt","id_token":"x.e30.x","account_id":"acc"}}`, "model = \"gpt-5.1\"\n")
	setPort(t, 3591)
	cx := codex(home)
	c, err := cx.ConnectHow()
	if err != nil || c.How != "joined" {
		t.Fatalf("not joined: %+v %v\n%s", c, err, read())
	}
	on := OnGateway()
	setPort(t, 3592)
	if _, err := Rewire(on); err != nil {
		t.Fatal(err)
	}
	cfg := read()
	if !strings.Contains(cfg, "127.0.0.1:3592") || strings.Contains(cfg, "127.0.0.1:3591") {
		t.Fatalf("Codex not moved:\n%s", cfg)
	}
	if !strings.Contains(cfg, `model = "gpt-5.1"`) || !cx.Joined() {
		t.Fatalf("Codex's own model lost:\n%s", cfg)
	}
	if d := cx.Drift(); d != nil {
		t.Fatalf("off after the move: %+v", d)
	}
}

// An agent taken off magpie before the port moved is left as it is: it is
// the user's to set again, not the move's.
func TestPortLeavesAnUnwiredAgent(t *testing.T) {
	t.Setenv("MAGPIE_ADDR", "")
	home, read := codexHome(t, "", "")
	setPort(t, 3591)
	cx := codex(home)
	if err := cx.Apply("model", "fake/m1"); err != nil {
		t.Fatal(err)
	}
	cfg := filepath.Join(home, ".codex", "config.toml")
	os.WriteFile(cfg, []byte(strings.ReplaceAll(read(), "127.0.0.1:3591", "127.0.0.1:9")), 0o644)
	on := OnGateway()
	setPort(t, 3592)
	if _, err := Rewire(on); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(read(), "127.0.0.1:3592") {
		t.Fatalf("an agent taken off magpie was moved:\n%s", read())
	}
}

// A magpie MAGPIE_ADDR puts beside the installed one tells the installed
// one's wiring by the port the installed one's Settings have, not 3425.
func TestDriftInstalledMagpieOnItsPort(t *testing.T) {
	home, _ := codexHome(t, "", "")
	setPort(t, 3591)
	t.Setenv("MAGPIE_ADDR", "127.0.0.1:3426")
	cx := codex(home)
	if err := cx.Apply("model", "fake/m1"); err != nil {
		t.Fatal(err)
	}
	cfg := filepath.Join(home, ".codex", "config.toml")
	os.WriteFile(cfg, []byte("openai_base_url = \"http://127.0.0.1:3591"+gateway.CodexPath+"\"\nmodel = \"fake/m1\"\n"), 0o644)
	if d := cx.Drift(); d != nil {
		t.Fatalf("the installed magpie's wiring taken for drift: %+v", d)
	}
}

// Moved, an agent still puts back what it had before magpie when switched
// off: its own endpoint and token, not magpie's at the old port, which
// setting it again there would otherwise have noted as its own.
func TestPortKeepsWhatAnAgentHadBefore(t *testing.T) {
	t.Setenv("MAGPIE_ADDR", "")
	home, _ := codexHome(t, "", "")
	managed := claudeManaged
	claudeManaged = func() string { return filepath.Join(home, "managed-settings.json") }
	t.Cleanup(func() { claudeManaged = managed })
	path := filepath.Join(home, ".claude", "settings.json")
	os.MkdirAll(filepath.Dir(path), 0o755)
	os.WriteFile(path, []byte(`{"env":{"ANTHROPIC_BASE_URL":"https://relay.example","ANTHROPIC_AUTH_TOKEN":"own-token"}}`), 0o644)
	setPort(t, 3591)
	cc := claude(home)
	var want string
	for _, o := range cc.Field("model").Options(cc.Values()) {
		if o.Ref == "fake/m1" {
			want = o.Value
		}
	}
	if err := cc.Apply("model", want); err != nil {
		t.Fatal(err)
	}
	on := OnGateway()
	setPort(t, 3592)
	if _, err := Rewire(on); err != nil {
		t.Fatal(err)
	}
	if u, _ := edit.GetJSON(path, "env.ANTHROPIC_BASE_URL"); u != "http://127.0.0.1:3592" {
		t.Fatalf("Claude Code not moved: %q", u)
	}
	if err := cc.Disconnect(); err != nil {
		t.Fatal(err)
	}
	u, _ := edit.GetJSON(path, "env.ANTHROPIC_BASE_URL")
	tok, _ := edit.GetJSON(path, "env.ANTHROPIC_AUTH_TOKEN")
	if u != "https://relay.example" || tok != "own-token" {
		t.Fatalf("switched off, Claude Code got %q %q back, not its own", u, tok)
	}
}

// #10581: HTTPS is optional on loopback. Change just the origin in the
// agents' own configs, leaving magpie's records of the HTTP writes alone.
func TestAgentsKeepLocalHTTPS(t *testing.T) {
	home, alma, shelley, wired := wiredAgents(t, true)
	const secure = "https://localhost:3591"
	if files := filesWith(home, secure); len(files) != 0 {
		t.Fatalf("TLS alone changed a new connection: %v", files)
	}
	plain := gateway.URL()
	for _, path := range filesWith(home, plain) {
		if magpieFile(path) {
			continue
		}
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(strings.ReplaceAll(string(b), plain, secure)), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	alma.repoint(plain, secure)
	shelley.repoint(plain, secure)
	check := func(step, unwanted string) {
		t.Helper()
		for _, a := range wired {
			if d := a.Drift(); d != nil || !a.Wired() {
				t.Errorf("%s: %s off: %+v", step, a.ID, d)
			}
		}
		for _, path := range filesWith(home, unwanted) {
			if !magpieFile(path) {
				t.Errorf("%s: %s still in %s", step, unwanted, path)
			}
		}
		if alma.repoint(unwanted, unwanted)+shelley.repoint(unwanted, unwanted) > 0 {
			t.Errorf("%s: %s in Alma or Shelley", step, unwanted)
		}
	}
	check("manual edit", plain)
	for _, a := range wired {
		if err := a.Reapply(); err != nil {
			t.Fatalf("%s: %v", a.ID, err)
		}
	}
	check("reapply", plain)
	for _, a := range wired {
		if a.Sync != nil {
			if err := synced(a.Sync); err != nil {
				t.Fatalf("%s: %v", a.ID, err)
			}
		}
	}
	check("sync", plain)
	for _, on := range []bool{true, false} {
		if rekey, err := SetKeyHere(on); err != nil || rekey != nil {
			t.Fatalf("local key %v: %v, %v", on, err, rekey)
		}
		check("key change", plain)
	}
	on := OnGateway()
	setPort(t, 3592)
	if _, err := Rewire(on); err != nil {
		t.Fatal(err)
	}
	check("move", secure)
	check("move", gateway.URL())
	for _, a := range wired {
		if a.Native != nil {
			continue // a live daemon owns its Disconnect
		}
		if err := a.Leave(); err != nil {
			t.Fatalf("disconnect %s: %v", a.ID, err)
		}
		fresh, err := Find(a.ID)
		if err != nil {
			t.Fatalf("find %s: %v", a.ID, err)
		}
		if err := fresh.Connect(); err != nil {
			t.Fatalf("connect %s: %v", a.ID, err)
		}
	}
	check("reconnect", gateway.URL())
}

// Claude Code already points at this gateway before Connect. Use the
// same Agent across a model pick and turning TLS off.
func TestClaudeLocalHTTPS(t *testing.T) {
	home, _ := codexHome(t, "", "")
	t.Setenv("MAGPIE_ADDR", "127.0.0.1:3591")
	if err := settings.SetHTTPS(true); err != nil {
		t.Fatal(err)
	}
	a := claude(home)
	const key = "env.ANTHROPIC_BASE_URL"
	const want = "https://localhost:3591"
	if err := edit.SetJSON(a.Path, edit.KV{Path: key, Value: want}); err != nil {
		t.Fatal(err)
	}
	if err := a.Connect(); err != nil {
		t.Fatal(err)
	}
	check := func(want string) {
		t.Helper()
		if u, _ := edit.GetJSON(a.Path, key); u != want || a.Check() != "" {
			t.Fatalf("got %q, want %q, check %s", u, want, a.Check())
		}
	}
	check(want)
	if err := a.Pick("model", "fake/m1"); err != nil {
		t.Fatal(err)
	}
	check(want)
	if err := a.Leave(); err != nil {
		t.Fatal(err)
	}
	if u, _ := edit.GetJSON(a.Path, key); u != "" {
		t.Fatal("disconnect left a gateway address")
	}
	a = claude(home)
	if err := a.Connect(); err != nil {
		t.Fatal(err)
	}
	check(want)
	if err := settings.SetHTTPS(false); err != nil {
		t.Fatal(err)
	}
	if a.Check() == "" {
		t.Fatal("TLS off, still connected over HTTPS")
	}
	if err := a.Reapply(); err != nil {
		t.Fatal(err)
	}
	check(gateway.URL())
}

// Another provider in the same file keeps its original address. An
// unchanged HTTPS URL doesn't opt a new entry in, nor does a URL with
// user info, a proxy prefix or a different port.
func TestLocalHTTPSInSharedFile(t *testing.T) {
	home, _ := codexHome(t, "", "")
	t.Setenv("MAGPIE_ADDR", "127.0.0.1:3591")
	if err := settings.SetHTTPS(true); err != nil {
		t.Fatal(err)
	}
	fakeMagpieAt(t, nil)
	path := filepath.Join(home, "providers.json")
	const base = "https://[::1]:3591/v1"
	const plain = "http://127.0.0.1:3591/v1"
	for _, tc := range []struct{ have, other, want string }{
		{base, plain, base},
		{base, plain + "0", base},
		{"", base, plain},
		{"https://localhost:35910/v1", base, plain},
		{"https://name@localhost:3591/v1", base, plain},
		{"https://localhost:3591/proxy/v1", base, plain},
		{"https://localhost:3591/v1?debug=1", base, plain},
		{"https://localhost:3591/v1#other", base, plain},
	} {
		if err := edit.SetJSON(path, edit.KV{Path: "magpie.baseURL", Value: tc.have}, edit.KV{Path: "other.baseURL", Value: tc.other}); err != nil {
			t.Fatal(err)
		}
		if err := synced(func() error {
			return edit.SetJSON(path, edit.KV{Path: "magpie.baseURL", Value: plain})
		}); err != nil {
			t.Fatal(err)
		}
		got, _ := edit.GetJSON(path, "magpie.baseURL")
		other, _ := edit.GetJSON(path, "other.baseURL")
		if got != tc.want || other != tc.other {
			t.Errorf("had %q and %q, got %q and %q", tc.have, tc.other, got, other)
		}
	}
}

func TestLocalHTTPSChangedWhileDisconnected(t *testing.T) {
	home, _ := codexHome(t, "", "")
	t.Setenv("MAGPIE_ADDR", "127.0.0.1:3591")
	if err := settings.SetHTTPS(true); err != nil {
		t.Fatal(err)
	}
	a := claude(home)
	const key = "env.ANTHROPIC_BASE_URL"
	for _, base := range []string{"https://localhost:3591", "http://127.0.0.1:3591"} {
		if err := edit.SetJSON(a.Path, edit.KV{Path: key, Value: base}); err != nil {
			t.Fatal(err)
		}
		if err := a.Connect(); err != nil {
			t.Fatal(err)
		}
		if u, _ := edit.GetJSON(a.Path, key); u != base {
			t.Fatalf("connected at %q, want %q", u, base)
		}
		if err := a.Leave(); err != nil {
			t.Fatal(err)
		}
	}
}
