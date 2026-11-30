// Package refdata keeps the device's copy of its reference data (contract 0058 §7): the kernel's /edge/config and
// every data set it names, so the outlet keeps selling from the last complete pull when the internet is gone
// (rangka-edge#7).
//
// On disk, under <dir>/refdata/:
//
//	config.json         the kernel's config answer as it came
//	sets/<set>.json     {set, pulled_at, items: [{name, row}]}, one file per set
//	state.json          {config_version, pulled_at, sets: {<set>: pulled_at}, last_error, last_try_at}
//
// Every file is written to a temporary name, fsynced and renamed, so a power cut leaves the previous copy. A set is
// written only after its last page arrived (done), so a half pull never replaces a whole one; the kernel wins for
// reference data (0006 §5.3) and the device never edits it.
package refdata

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/rangka-os/rangka-edge/internal/edgesync"
)

// maxPages stops a kernel that never answers done from filling the disk.
const maxPages = 10000

// Source is the kernel side of a pull (edgesync.Client).
type Source interface {
	Config(ctx context.Context, etag string) (edgesync.Config, bool, error)
	Data(ctx context.Context, set, cursor string) (edgesync.DataPage, error)
}

// Row is one record of a set as stored.
type Row struct {
	Name string          `json:"name"`
	Row  json.RawMessage `json:"row"`
}

// Set is a stored data set.
type Set struct {
	Set      string    `json:"set"`
	PulledAt time.Time `json:"pulled_at"`
	Items    []Row     `json:"items"`
}

// State says what the device holds and how the last pull went.
type State struct {
	ConfigVersion string               `json:"config_version"`
	PulledAt      time.Time            `json:"pulled_at"` // last pull where config and every set arrived complete
	Sets          map[string]time.Time `json:"sets"`
	PullIntervalS int                  `json:"pull_interval_s"`
	LastTryAt     time.Time            `json:"last_try_at"`
	LastError     string               `json:"last_error,omitempty"`
}

// Store is the on-disk copy. Its methods are safe for concurrent use within one process.
type Store struct {
	dir string
	mu  sync.Mutex
	Now func() time.Time
}

// Open prepares <dir>/refdata.
func Open(dir string) (*Store, error) {
	d := filepath.Join(dir, "refdata")
	if err := os.MkdirAll(filepath.Join(d, "sets"), 0o700); err != nil {
		return nil, err
	}
	return &Store{dir: d}, nil
}

func (s *Store) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

// State reads state.json; a device that never pulled has the zero State.
func (s *Store) State() (State, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.state()
}

func (s *Store) state() (State, error) {
	var st State
	b, err := os.ReadFile(filepath.Join(s.dir, "state.json"))
	if errors.Is(err, os.ErrNotExist) {
		return State{Sets: map[string]time.Time{}}, nil
	}
	if err != nil {
		return st, err
	}
	if err := json.Unmarshal(b, &st); err != nil {
		return st, fmt.Errorf("refdata state: %w", err)
	}
	if st.Sets == nil {
		st.Sets = map[string]time.Time{}
	}
	return st, nil
}

// Config returns the stored config answer, or nil when none was pulled yet.
func (s *Store) Config() (json.RawMessage, error) {
	b, err := os.ReadFile(filepath.Join(s.dir, "config.json"))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	return b, err
}

// Set returns a stored set; ok is false when the device never received it completely.
func (s *Store) Set(name string) (Set, bool, error) {
	if !validSet(name) {
		return Set{}, false, nil
	}
	var out Set
	b, err := os.ReadFile(s.setPath(name))
	if errors.Is(err, os.ErrNotExist) {
		return out, false, nil
	}
	if err != nil {
		return out, false, err
	}
	if err := json.Unmarshal(b, &out); err != nil {
		return out, false, fmt.Errorf("refdata set %s: %w", name, err)
	}
	return out, true, nil
}

func (s *Store) setPath(name string) string { return filepath.Join(s.dir, "sets", name+".json") }

// validSet keeps a set name from naming a path outside sets/.
func validSet(name string) bool {
	return name != "" && !strings.ContainsAny(name, `/\.:`) && len(name) <= 128
}

// Report is what one pull did.
type Report struct {
	ConfigChanged bool
	Sets          map[string]int // rows per set pulled
}

// Pull fetches the config (304 keeps the stored one) and every data set it names, swapping each set only once it
// arrived whole, and records the outcome in state.json. A set the config no longer names is removed. On an error the
// sets already swapped stay, the others keep their previous copy, and state.pulled_at keeps the last complete pull.
func (s *Store) Pull(ctx context.Context, src Source) (Report, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rep := Report{Sets: map[string]int{}}
	st, err := s.state()
	if err != nil {
		return rep, err
	}
	st.LastTryAt = s.now().UTC()
	fail := func(err error) (Report, error) {
		st.LastError = err.Error()
		_ = s.writeJSON(filepath.Join(s.dir, "state.json"), st)
		return rep, err
	}
	have, _ := s.Config()
	etag := st.ConfigVersion
	if have == nil {
		etag = ""
	}
	cfg, notModified, err := src.Config(ctx, etag)
	if err != nil {
		return fail(fmt.Errorf("config: %w", err))
	}
	var sets []string
	if notModified {
		var stored edgesync.Config
		if err := json.Unmarshal(have, &stored); err != nil {
			return fail(fmt.Errorf("stored config: %w", err))
		}
		sets = stored.DataSets
	} else {
		if err := s.writeRaw(filepath.Join(s.dir, "config.json"), cfg.Raw); err != nil {
			return fail(err)
		}
		rep.ConfigChanged = cfg.Version != st.ConfigVersion
		st.ConfigVersion = cfg.Version
		if cfg.Sync.PullIntervalS > 0 {
			st.PullIntervalS = cfg.Sync.PullIntervalS
		}
		sets = cfg.DataSets
	}
	for _, name := range sets {
		if !validSet(name) {
			return fail(fmt.Errorf("config names data set %q, which cannot be stored", name))
		}
		n, at, err := s.pullSet(ctx, src, name)
		if err != nil {
			return fail(fmt.Errorf("data set %s: %w", name, err))
		}
		rep.Sets[name] = n
		st.Sets[name] = at
	}
	for name := range st.Sets {
		if !slices.Contains(sets, name) {
			_ = os.Remove(s.setPath(name))
			delete(st.Sets, name)
		}
	}
	st.PulledAt = s.now().UTC()
	st.LastError = ""
	if err := s.writeJSON(filepath.Join(s.dir, "state.json"), st); err != nil {
		return rep, err
	}
	return rep, nil
}

func (s *Store) pullSet(ctx context.Context, src Source, name string) (int, time.Time, error) {
	out := Set{Set: name, Items: []Row{}}
	cursor := ""
	for page := 0; ; page++ {
		if page >= maxPages {
			return 0, time.Time{}, fmt.Errorf("more than %d pages", maxPages)
		}
		p, err := src.Data(ctx, name, cursor)
		if err != nil {
			return 0, time.Time{}, err
		}
		for _, it := range p.Items {
			if !it.Deleted {
				out.Items = append(out.Items, Row{Name: it.Name, Row: it.Row})
			}
		}
		if p.Done {
			break
		}
		if p.NextCursor == cursor {
			return 0, time.Time{}, errors.New("the kernel answered the same cursor again")
		}
		cursor = p.NextCursor
	}
	out.PulledAt = s.now().UTC()
	if err := s.writeJSON(s.setPath(name), out); err != nil {
		return 0, time.Time{}, err
	}
	return len(out.Items), out.PulledAt, nil
}

func (s *Store) writeJSON(path string, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return s.writeRaw(path, b)
}

// writeRaw writes path atomically: a temporary file of its own (so a `pull` next to `serve` never shares one), fsync,
// rename, fsync of the directory (best effort). Two processes writing the same set both finish; the last rename wins.
func (s *Store) writeRaw(path string, b []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".*.tmp")
	if err != nil {
		return err
	}
	tmp := f.Name()
	ok := false
	defer func() {
		if !ok {
			os.Remove(tmp)
		}
	}()
	if _, err := f.Write(b); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		return err
	}
	ok = true
	if d, err := os.Open(filepath.Dir(path)); err == nil {
		_ = d.Sync()
		d.Close()
	}
	return nil
}
