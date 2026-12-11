package install

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const userSettings = `{
  "model": "opus",
  "hooks": {
    "Stop": [
      {
        "hooks": [
          { "type": "command", "command": "notify-me", "timeout": 5 }
        ]
      }
    ]
  },
  "zeta": true
}
`

func TestHooksRoundTrip(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "settings.json")
	if err := os.WriteFile(p, []byte(userSettings), 0o600); err != nil {
		t.Fatal(err)
	}
	specs := []hookSpec{
		{"SessionStart", "/opt/klaigo hook --harness claude session-start"},
		{"UserPromptSubmit", "/opt/klaigo hook --harness claude prompt"},
		{"Stop", "/opt/klaigo hook --harness claude stop"},
	}
	if changed, err := editHooksFile(p, "claude", specs, false); err != nil || !changed {
		t.Fatalf("install: changed=%v err=%v", changed, err)
	}
	if changed, err := editHooksFile(p, "claude", specs, false); err != nil || changed {
		t.Fatalf("reinstall should be a no-op: changed=%v err=%v", changed, err)
	}
	b, _ := os.ReadFile(p)
	s := string(b)
	if strings.Count(s, "klaigo hook") != 3 || !strings.Contains(s, "notify-me") {
		t.Fatalf("unexpected settings:\n%s", s)
	}
	if strings.Index(s, `"model"`) > strings.Index(s, `"zeta"`) {
		t.Fatalf("top-level order changed:\n%s", s)
	}
	if _, err := os.Stat(p + ".klaigo-backup"); err != nil {
		t.Fatal("no backup written")
	}
	if _, err := editHooksFile(p, "claude", nil, true); err != nil {
		t.Fatal(err)
	}
	b, _ = os.ReadFile(p)
	if strings.Contains(string(b), "klaigo") || !strings.Contains(string(b), "notify-me") {
		t.Fatalf("uninstall left:\n%s", b)
	}
}

func TestHooksRemovesEmptyHooksKey(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "hooks.json")
	specs := []hookSpec{{"Stop", "/opt/klaigo hook --harness codex stop"}}
	if _, err := editHooksFile(p, "codex", specs, false); err != nil {
		t.Fatal(err)
	}
	if _, err := editHooksFile(p, "codex", nil, true); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(p); !os.IsNotExist(err) {
		t.Fatalf("a hooks file klaigo created should be removed once empty, stat: %v", err)
	}

	// A file that existed keeps its content and loses the backup.
	orig := "{\n  \"model\": \"x\"\n}\n"
	if err := os.WriteFile(p, []byte(orig), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := editHooksFile(p, "codex", specs, false); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(p + ".klaigo-backup"); string(b) != orig {
		t.Fatalf("backup %q", b)
	}
	if _, err := editHooksFile(p, "codex", nil, true); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(p); strings.TrimSpace(string(b)) != strings.TrimSpace(orig) {
		t.Fatalf("after uninstall: %s", b)
	}
	if _, err := os.Stat(p + ".klaigo-backup"); !os.IsNotExist(err) {
		t.Fatal("backup left after uninstall")
	}
}

func TestCodexTrustRoundTrip(t *testing.T) {
	dir := t.TempDir()
	hooks, config := codexPaths(dir)
	orig := "model = \"gpt\"\n\n[features]\nhooks = true\n\n[hooks.state.\"other:session_start:0:0\"]\ntrusted_hash = \"sha256:abc\"\n"
	if err := os.WriteFile(config, []byte(orig), 0o600); err != nil {
		t.Fatal(err)
	}
	specs := []hookSpec{
		{"SessionStart", "/opt/klaigo hook --harness codex session-start"},
		{"UserPromptSubmit", "/opt/klaigo hook --harness codex prompt"},
		{"Stop", "/opt/klaigo hook --harness codex stop"},
	}
	if _, err := editHooksFile(hooks, "codex", specs, false); err != nil {
		t.Fatal(err)
	}
	entries, err := codexTrustEntries(hooks)
	if err != nil || len(entries) != 3 {
		t.Fatalf("entries %v err %v", entries, err)
	}
	for k := range entries {
		if !strings.HasPrefix(k, hooks+":") {
			t.Fatalf("bad key %s", k)
		}
	}
	if err := editCodexTrust(config, hooks, entries, false); err != nil {
		t.Fatal(err)
	}
	if err := editCodexTrust(config, hooks, entries, false); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(config)
	if strings.Count(string(b), "trusted_hash") != 4 {
		t.Fatalf("expected 4 trust entries:\n%s", b)
	}
	if err := editCodexTrust(config, hooks, entries, true); err != nil {
		t.Fatal(err)
	}
	b, _ = os.ReadFile(config)
	if strings.TrimSpace(string(b)) != strings.TrimSpace(orig) {
		t.Fatalf("uninstall did not restore config:\n%s", b)
	}
}

func TestCodexHookHashShape(t *testing.T) {
	// Key order, defaults and the absence of the matcher for prompt events.
	a := CodexHookHash("user_prompt_submit", "ignored", map[string]any{"type": "command", "command": "x", "timeout": 2})
	b := CodexHookHash("user_prompt_submit", "", map[string]any{"command": "x", "type": "command", "timeout": 2, "async": false})
	if a != b {
		t.Fatal("hash depends on key order, defaults or an ignored matcher")
	}
}
