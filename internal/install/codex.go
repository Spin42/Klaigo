package install

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

var codexSnake = map[string]string{
	"SessionStart":     "session_start",
	"UserPromptSubmit": "user_prompt_submit",
	"Stop":             "stop",
}

// CodexHookHash is Codex's trust fingerprint of one hook handler: the
// sha256 of the normalized declaration serialized as compact JSON with
// sorted keys. Codex skips user hooks whose fingerprint is not stored in
// [hooks.state] of config.toml. Matchers are omitted for events that ignore
// them and when unset.
func CodexHookHash(eventSnake, matcher string, handler map[string]any) string {
	h := map[string]any{}
	for k, v := range handler {
		switch k {
		case "commandWindows":
			continue
		case "additionalContextLimit":
			if n, ok := asInt(v); ok && n == 2500 {
				continue
			}
		}
		if v != nil {
			h[k] = v
		}
	}
	if _, ok := h["timeout"]; !ok {
		h["timeout"] = 600
	}
	if _, ok := h["async"]; !ok {
		h["async"] = false
	}
	decl := map[string]any{"event_name": eventSnake, "hooks": []any{h}}
	if matcher != "" && eventSnake != "user_prompt_submit" && eventSnake != "stop" {
		decl["matcher"] = matcher
	}
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(decl) // map keys are emitted sorted
	sum := sha256.Sum256(bytes.TrimSpace(b.Bytes()))
	return "sha256:" + hex.EncodeToString(sum[:])
}

func asInt(v any) (int64, bool) {
	switch n := v.(type) {
	case json.Number:
		i, err := n.Int64()
		return i, err == nil
	case float64:
		return int64(n), true
	case int:
		return int64(n), true
	}
	return 0, false
}

// codexTrustEntries returns config.toml keys and fingerprints for klaigo's
// handlers in hooks.json.
func codexTrustEntries(hooksPath string) (map[string]string, error) {
	b, err := os.ReadFile(hooksPath)
	if err != nil {
		return nil, err
	}
	var f struct {
		Hooks map[string][]struct {
			Matcher string           `json:"matcher"`
			Hooks   []map[string]any `json:"hooks"`
		} `json:"hooks"`
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	if err := dec.Decode(&f); err != nil {
		return nil, err
	}
	out := map[string]string{}
	for ev, groups := range f.Hooks {
		snake, ok := codexSnake[ev]
		if !ok {
			continue
		}
		for gi, g := range groups {
			for hi, h := range g.Hooks {
				if c, _ := h["command"].(string); !isOurs(c, "codex") {
					continue
				}
				key := fmt.Sprintf("%s:%s:%d:%d", hooksPath, snake, gi, hi)
				out[key] = CodexHookHash(snake, g.Matcher, h)
			}
		}
	}
	return out, nil
}

var trustHeader = regexp.MustCompile(`^\[hooks\.state\."(.*)"\]\s*$`)

// editCodexTrust removes the [hooks.state] tables named in entries and,
// unless remove, writes them again with their fingerprints.
// Other tables are left byte for byte.
func editCodexTrust(configPath, hooksPath string, entries map[string]string, remove bool) error {
	b, err := os.ReadFile(configPath)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	lines := strings.Split(string(b), "\n")
	var out []string
	skipping := false
	for _, l := range lines {
		if m := trustHeader.FindStringSubmatch(l); m != nil {
			_, ours := entries[m[1]]
			skipping = ours
			if skipping {
				continue
			}
		} else if strings.HasPrefix(strings.TrimSpace(l), "[") {
			skipping = false
		}
		if !skipping {
			out = append(out, l)
		}
	}
	text := strings.TrimRight(strings.Join(out, "\n"), "\n") + "\n"
	if !remove {
		keys := make([]string, 0, len(entries))
		for k := range entries {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			text += fmt.Sprintf("\n# klaigo hook, trusted by klaigo install --codex-pretrust\n[hooks.state.%q]\ntrusted_hash = %q\n", k, entries[k])
		}
	}
	backup := configPath + ".klaigo-backup"
	if remove {
		if err := writeAtomic(configPath, []byte(dropOrphanComments(text))); err != nil {
			return err
		}
		_ = os.Remove(backup)
		return nil
	}
	if err := keepBackup(backup, b); err != nil {
		return err
	}
	return writeAtomic(configPath, []byte(dropOrphanComments(text)))
}

// dropOrphanComments removes klaigo's comment lines left without a table.
func dropOrphanComments(text string) string {
	lines := strings.Split(text, "\n")
	var out []string
	for i, l := range lines {
		if strings.HasPrefix(l, "# klaigo hook, trusted by klaigo install") {
			if i+1 >= len(lines) || !strings.HasPrefix(lines[i+1], "[hooks.state.") {
				continue
			}
		}
		out = append(out, l)
	}
	return strings.Join(out, "\n")
}

func codexPaths(home string) (hooks, config string) {
	return filepath.Join(home, "hooks.json"), filepath.Join(home, "config.toml")
}
