// Package ingest reads agent-harness session data and keeps metadata only:
// session, directory, timestamps of human prompts and agent messages, and
// turn durations. Content is parsed in memory and discarded.
package ingest

import (
	"bufio"
	"bytes"
	"errors"
	"io"
	"os"
	"strconv"
	"time"

	"github.com/klaigo/klaigo/internal/store"
)

type Stats struct {
	Files, Human, Agent, Turns int
}

func (a *Stats) add(b Stats) {
	a.Files += b.Files
	a.Human += b.Human
	a.Agent += b.Agent
	a.Turns += b.Turns
}

// Source is one harness's passive session data.
type Source interface {
	Harness() string
	Available() bool
	Ingest(st *store.Store) (Stats, error)
}

func Sources() []Source {
	return []Source{Claude{}, Codex{}, Hermes{}}
}

// All ingests every available source. Errors from one source do not stop
// the others.
func All(st *store.Store) (map[string]Stats, error) {
	out := map[string]Stats{}
	var errs []error
	for _, src := range Sources() {
		if !src.Available() {
			continue
		}
		s, err := src.Ingest(st)
		out[src.Harness()] = s
		if err != nil {
			errs = append(errs, errors.New(src.Harness()+": "+err.Error()))
		}
	}
	return out, errors.Join(errs...)
}

// jsonlFile feeds each complete new line of path to fn, starting at the
// stored cursor. A file that shrank or was replaced is read from the start.
// The cursor advances only past complete lines.
func jsonlFile(st *store.Store, source, path string, fn func(line []byte) error) (bool, error) {
	fi, err := os.Stat(path)
	if err != nil {
		return false, err
	}
	pos, aux := st.Cursor(source)
	ident := strconv.FormatInt(fi.ModTime().UnixNano(), 10) + ":" + strconv.FormatInt(fi.Size(), 10)
	if aux == ident {
		return false, nil
	}
	if fi.Size() < pos {
		pos = 0
	}
	f, err := os.Open(path)
	if err != nil {
		return false, err
	}
	defer f.Close()
	if _, err := f.Seek(pos, io.SeekStart); err != nil {
		return false, err
	}
	r := bufio.NewReaderSize(f, 1<<20)
	err = st.Tx(func(st *store.Store) error {
		for {
			line, err := r.ReadBytes('\n')
			if err == io.EOF {
				break // an incomplete trailing line is read again next time
			}
			if err != nil {
				return err
			}
			pos += int64(len(line))
			line = bytes.TrimSpace(line)
			if len(line) == 0 {
				continue
			}
			if err := fn(line); err != nil {
				return err
			}
		}
		return st.SetCursor(source, pos, ident)
	})
	return true, err
}

func parseTime(s string) (time.Time, bool) {
	if s == "" {
		return time.Time{}, false
	}
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return time.Time{}, false
	}
	return t, true
}
