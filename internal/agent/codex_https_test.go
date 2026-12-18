package agent

import (
	"testing"

	"github.com/yetone/magpie/internal/edit"
	"github.com/yetone/magpie/internal/gateway"
	"github.com/yetone/magpie/internal/settings"
)

// A user already reaching this gateway over HTTPS turns on the Agents
// switch. Keep that address for both the built-in provider and old threads.
func TestCodexKeepsLocalHTTPS(t *testing.T) {
	home, _ := codexHome(t, chatGPTAuth, `model = "gpt-5.5"
openai_base_url = "https://localhost:3425/backend-api/codex"
`)
	t.Setenv("MAGPIE_ADDR", "127.0.0.1:3425")
	if err := settings.SetHTTPS(true); err != nil {
		t.Fatal(err)
	}
	cx := codex(home)
	if err := cx.Connect(); err != nil {
		t.Fatal(err)
	}
	check := func(when string) {
		t.Helper()
		if u, _ := edit.GetTOMLTop(cx.Path, "openai_base_url"); u != "https://localhost:3425/backend-api/codex" {
			t.Errorf("%s: openai_base_url = %q", when, u)
		}
		if p, _ := edit.GetTOMLTable(cx.Path, "model_providers.magpie"); p["base_url"] != "https://localhost:3425/v1" {
			t.Errorf("%s: provider base_url = %q", when, p["base_url"])
		}
		if next := codex(home); !next.Wired() || !next.Routed() || next.Check() != "" {
			t.Errorf("%s: not connected: %s", when, next.Check())
		}
	}
	check("connect")
	if !cx.Joined() {
		t.Fatal("lost the built-in provider's models")
	}
	if err := cx.Pick("model", "fake/m1"); err != nil {
		t.Fatal(err)
	}
	check("pick")
	if err := synced(cx.Sync); err != nil {
		t.Fatal(err)
	}
	check("sync")
	if err := cx.Disconnect(); err != nil {
		t.Fatal(err)
	}
	if u, _ := edit.GetTOMLTop(cx.Path, "openai_base_url"); u != "" {
		t.Fatalf("disconnect left %q", u)
	}
	if err := cx.Connect(); err != nil {
		t.Fatal(err)
	}
	check("reconnect")
}

func TestCodexLocalHTTPSKeyChange(t *testing.T) {
	home, _ := codexHome(t, chatGPTAuth, `model = "gpt-5.5"
openai_base_url = "https://127.0.0.1:3591/backend-api/codex"
`)
	t.Setenv("MAGPIE_ADDR", "127.0.0.1:3591")
	if err := settings.SetHTTPS(true); err != nil {
		t.Fatal(err)
	}
	cx := codex(home)
	if err := cx.Connect(); err != nil {
		t.Fatal(err)
	}
	for _, on := range []bool{true, false} {
		if err := settings.SetLocalKey(on); err != nil {
			t.Fatal(err)
		}
		if err := synced(cx.Sync); err != nil {
			t.Fatal(err)
		}
		key := ""
		if on {
			key = "/" + gateway.LocalKey()
		}
		u, _ := edit.GetTOMLTop(cx.Path, "openai_base_url")
		if u != "https://127.0.0.1:3591"+key+"/backend-api/codex" || !cx.Joined() {
			t.Fatalf("key enabled %v: joined %v, address %s", on, cx.Joined(), gateway.HideLocalKey(u))
		}
	}
}

// A port move follows this gateway, keeping the user's choice of HTTPS.
func TestCodexLocalHTTPSPortMove(t *testing.T) {
	home, _ := codexHome(t, chatGPTAuth, `model = "gpt-5.5"
openai_base_url = "https://localhost:3591/backend-api/codex"
`)
	t.Setenv("MAGPIE_ADDR", "")
	setPort(t, 3591)
	if err := settings.SetHTTPS(true); err != nil {
		t.Fatal(err)
	}
	cx := codex(home)
	if err := cx.Connect(); err != nil {
		t.Fatal(err)
	}
	on := OnGateway()
	setPort(t, 3592)
	if _, err := Rewire(on); err != nil {
		t.Fatal(err)
	}
	if u, _ := edit.GetTOMLTop(cx.Path, "openai_base_url"); u != "https://localhost:3592/backend-api/codex" || !cx.Joined() {
		t.Fatalf("after port move: joined %v, address %q", cx.Joined(), u)
	}
	if p, _ := edit.GetTOMLTable(cx.Path, "model_providers.magpie"); p["base_url"] != "https://localhost:3592/v1" {
		t.Errorf("provider after port move = %q", p["base_url"])
	}
}

func TestCodexLocalHTTPSProvider(t *testing.T) {
	home, _ := codexHome(t, `{"OPENAI_API_KEY":"sk-x"}`, `[model_providers.magpie]
base_url = "https://[::1]:3591/v1"
experimental_bearer_token = "magpie"
`)
	t.Setenv("MAGPIE_ADDR", "[::1]:3591")
	if err := settings.SetHTTPS(true); err != nil {
		t.Fatal(err)
	}
	cx := codex(home)
	if err := cx.Apply("model", "fake/m1"); err != nil {
		t.Fatal(err)
	}
	p, err := edit.GetTOMLTable(cx.Path, "model_providers.magpie")
	if err != nil || p["base_url"] != "https://[::1]:3591/v1" || cx.Check() != "" {
		t.Fatalf("provider = %q, check %q, err %v", p["base_url"], cx.Check(), err)
	}
}

func TestCodexLocalHTTPSOnlyThisGateway(t *testing.T) {
	for _, tc := range []struct {
		name, url string
		https     bool
	}{
		{"no preference", "", true},
		{"TLS off", "https://localhost:3591/backend-api/codex", false},
		{"different port", "https://localhost:9999/backend-api/codex", true},
		{"userinfo", "https://user@localhost:3591/backend-api/codex", true},
		{"query", "https://localhost:3591/?next=/backend-api/codex", true},
		{"fragment", "https://localhost:3591/#/backend-api/codex", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home, _ := codexHome(t, chatGPTAuth, "model = \"gpt-5.5\"\nopenai_base_url = \""+tc.url+"\"\n")
			t.Setenv("MAGPIE_ADDR", "127.0.0.1:3591")
			if err := settings.SetHTTPS(tc.https); err != nil {
				t.Fatal(err)
			}
			cx := codex(home)
			if cx.Routed() {
				t.Fatal("treated as this gateway before connect")
			}
			if err := cx.Connect(); err != nil {
				t.Fatal(err)
			}
			if u, _ := edit.GetTOMLTop(cx.Path, "openai_base_url"); u != "http://127.0.0.1:3591/backend-api/codex" {
				t.Errorf("openai_base_url = %q", u)
			}
		})
	}
}
