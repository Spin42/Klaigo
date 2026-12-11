package ingest

import (
	"encoding/json"
	"testing"
)

func TestClaudeKind(t *testing.T) {
	cases := map[string]string{
		`{"type":"user","origin":{"kind":"human"},"message":{"content":"fix the build"}}`:                         "human",
		`{"type":"user","origin":{"kind":"task-notification"},"message":{"content":"<task-notification>"}}`:      "",
		`{"type":"user","message":{"content":[{"type":"tool_result","content":"ok"}]}}`:                          "",
		`{"type":"user","isMeta":true,"message":{"content":"<system-reminder>x"}}`:                               "",
		`{"type":"user","isSidechain":true,"message":{"content":"subagent prompt"}}`:                             "",
		`{"type":"user","message":{"content":"legacy typed prompt"}}`:                                            "human",
		`{"type":"user","message":{"content":"<local-command-stdout>x"}}`:                                        "",
		`{"type":"user","message":{"content":"<command-name>/clear</command-name>"}}`:                            "human",
		`{"type":"user","turnOrigin":"peer","message":{"content":"from another session"}}`:                       "",
		`{"type":"user","message":{"content":[{"type":"text","text":"typed with image"},{"type":"image"}]}}`:     "human",
		`{"type":"assistant","message":{"content":[{"type":"text","text":"done"}]}}`:                             "agent",
		`{"type":"assistant","isSidechain":true,"message":{"content":[{"type":"text","text":"subagent says"}]}}`: "",
	}
	for in, want := range cases {
		var l claudeLine
		if err := json.Unmarshal([]byte(in), &l); err != nil {
			t.Fatal(err)
		}
		if got := ClaudeKind(&l); got != want {
			t.Errorf("%s: got %q want %q", in, got, want)
		}
	}
}
