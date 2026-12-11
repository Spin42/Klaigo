package install

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
)

// kv is one top-level member of a JSON object, kept in file order so that
// editing the hooks of a settings file leaves the rest of it as it was.
type kv struct {
	K string
	V json.RawMessage
}

func decodeOrdered(b []byte) ([]kv, error) {
	if len(bytes.TrimSpace(b)) == 0 {
		return nil, nil
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	t, err := dec.Token()
	if err != nil {
		return nil, err
	}
	if d, ok := t.(json.Delim); !ok || d != '{' {
		return nil, errors.New("not a JSON object")
	}
	var out []kv
	for dec.More() {
		t, err := dec.Token()
		if err != nil {
			return nil, err
		}
		k, _ := t.(string)
		var v json.RawMessage
		if err := dec.Decode(&v); err != nil {
			return nil, err
		}
		out = append(out, kv{k, v})
	}
	return out, nil
}

func encodeOrdered(kvs []kv) ([]byte, error) {
	var c bytes.Buffer
	c.WriteByte('{')
	for i, e := range kvs {
		if i > 0 {
			c.WriteByte(',')
		}
		k, _ := json.Marshal(e.K)
		c.Write(k)
		c.WriteByte(':')
		c.Write(e.V)
	}
	c.WriteByte('}')
	var out bytes.Buffer
	if err := json.Indent(&out, c.Bytes(), "", "  "); err != nil {
		return nil, err
	}
	out.WriteByte('\n')
	return out.Bytes(), nil
}

// hookSpec is one klaigo hook: the harness's event name and our command.
type hookSpec struct {
	Event   string
	Command string
}

// isOurs recognizes the commands klaigo installs.
func isOurs(cmd, harness string) bool {
	return strings.Contains(cmd, "klaigo") && strings.Contains(cmd, " hook --harness "+harness+" ")
}

// editHooksFile adds (or, with remove, deletes) klaigo's handlers in a
// Claude-Code-style hooks object: {"hooks": {Event: [{"hooks": [handler]}]}}.
// Everything that is not a klaigo handler is preserved.
func editHooksFile(path, harness string, specs []hookSpec, remove bool) (changed bool, err error) {
	orig, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return false, err
	}
	kvs, err := decodeOrdered(orig)
	if err != nil {
		return false, fmt.Errorf("%s: %w", path, err)
	}
	hooks := map[string][]map[string]any{}
	idx := -1
	for i, e := range kvs {
		if e.K == "hooks" {
			idx = i
			dec := json.NewDecoder(bytes.NewReader(e.V))
			dec.UseNumber()
			if err := dec.Decode(&hooks); err != nil {
				return false, fmt.Errorf("%s: hooks: %w", path, err)
			}
		}
	}
	// Drop existing klaigo handlers so install is idempotent and uninstall
	// removes exactly what install added.
	for ev, groups := range hooks {
		var keep []map[string]any
		for _, g := range groups {
			hs, _ := g["hooks"].([]any)
			var kept []any
			for _, h := range hs {
				m, _ := h.(map[string]any)
				if c, _ := m["command"].(string); m != nil && isOurs(c, harness) {
					continue
				}
				kept = append(kept, h)
			}
			if len(hs) > 0 && len(kept) == 0 {
				continue
			}
			g["hooks"] = kept
			keep = append(keep, g)
		}
		if len(keep) == 0 {
			delete(hooks, ev)
		} else {
			hooks[ev] = keep
		}
	}
	if !remove {
		for _, s := range specs {
			hooks[s.Event] = append(hooks[s.Event], map[string]any{
				"hooks": []any{map[string]any{"type": "command", "command": s.Command, "timeout": 2}},
			})
		}
	}
	if len(hooks) == 0 {
		if idx >= 0 {
			kvs = append(kvs[:idx], kvs[idx+1:]...)
		}
	} else {
		raw, err := marshalNoEscape(hooks)
		if err != nil {
			return false, err
		}
		if idx >= 0 {
			kvs[idx].V = raw
		} else {
			kvs = append(kvs, kv{"hooks", raw})
		}
	}
	out, err := encodeOrdered(kvs)
	if err != nil {
		return false, err
	}
	if bytes.Equal(bytes.TrimSpace(out), bytes.TrimSpace(orig)) {
		return false, nil
	}
	backup := path + ".klaigo-backup"
	if remove {
		// A file klaigo created has no backup; once empty again it goes.
		_, berr := os.Stat(backup)
		if os.IsNotExist(berr) && bytes.Equal(bytes.TrimSpace(out), []byte("{}")) {
			return true, os.Remove(path)
		}
		if err := writeAtomic(path, out); err != nil {
			return false, err
		}
		_ = os.Remove(backup)
		return true, nil
	}
	if err := keepBackup(backup, orig); err != nil {
		return false, err
	}
	return true, writeAtomic(path, out)
}

// keepBackup saves a file's content from before klaigo first changed it.
func keepBackup(backup string, orig []byte) error {
	if len(orig) == 0 {
		return nil
	}
	if _, err := os.Stat(backup); !os.IsNotExist(err) {
		return nil
	}
	return os.WriteFile(backup, orig, 0o600)
}

func marshalNoEscape(v any) (json.RawMessage, error) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimSpace(b.Bytes()), nil
}

func writeAtomic(path string, b []byte) error {
	mode := os.FileMode(0o600)
	if fi, err := os.Stat(path); err == nil {
		mode = fi.Mode().Perm()
	}
	tmp := path + ".klaigo-tmp"
	if err := os.WriteFile(tmp, b, mode); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
