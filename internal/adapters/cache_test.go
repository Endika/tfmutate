package adapters

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/Endika/tfmutate/internal/domain"
)

const key = "abcdef0123456789"

func TestDirCacheRoundTrip(t *testing.T) {
	dir := t.TempDir()
	c := &DirCache{Dir: dir}
	if _, ok := c.Get(key); ok {
		t.Fatal("hit on an empty cache")
	}
	want := domain.Verdict{Killed: true, KilledBy: []domain.TestID{"t::a", "t::b"}}
	if err := c.Put(key, want); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "ab", key+".json")); err != nil {
		t.Errorf("entry not at Dir/ab/<key>.json: %v", err)
	}
	if got, ok := c.Get(key); !ok || !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v %v, want %+v", got, ok, want)
	}
	surv := domain.Verdict{}
	if err := (&DirCache{Dir: dir}).Put("ab99", surv); err != nil {
		t.Fatal(err)
	}
	if got, ok := c.Get("ab99"); !ok || got.Killed || len(got.KilledBy) != 0 {
		t.Errorf("survivor: %+v %v", got, ok)
	}
	if err := c.Put(key, domain.Verdict{}); err != nil { // overwrite
		t.Fatal(err)
	}
	if got, _ := c.Get(key); got.Killed {
		t.Error("overwrite not visible")
	}
	if entries, _ := os.ReadDir(filepath.Join(dir, "ab")); len(entries) != 2 {
		t.Errorf("temporary files left behind: %v", entries)
	}
}

func TestDirCacheMissingEntryIsSilent(t *testing.T) {
	var w warnings
	c := &DirCache{Dir: t.TempDir(), Warn: w.warn}
	c.Get(key)
	if w.Len() != 0 {
		t.Errorf("warned on a plain miss: %q", w.String())
	}
}

func TestDirCacheCorruptEntryIsAMissWarnedOnce(t *testing.T) {
	dir := t.TempDir()
	var w warnings
	c := &DirCache{Dir: dir, Warn: w.warn}
	// Truncated, JSON null, and decodable but without the schema marker.
	for k, text := range map[string]string{"abc1": `{"killed": tr`, "abc2": `null`, "abc3": `{"killed":true}`} {
		if err := os.MkdirAll(filepath.Join(dir, "ab"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "ab", k+".json"), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, k := range []string{"abc1", "abc2", "abc3"} {
		if _, ok := c.Get(k); ok {
			t.Errorf("%s: corrupt entry was a hit", k)
		}
	}
	if n := strings.Count(w.String(), "\n"); n != 1 || !strings.Contains(w.String(), "ignoring unreadable cache entry") || !strings.Contains(w.String(), "abc1.json") {
		t.Errorf("want exactly one warning naming the first entry, got %q", w.String())
	}
	// A rewritten entry is usable again.
	if err := c.Put("abc1", domain.Verdict{Killed: true}); err != nil {
		t.Fatal(err)
	}
	if got, ok := c.Get("abc1"); !ok || !got.Killed {
		t.Errorf("got %+v %v", got, ok)
	}
}

func TestDirCacheEmptyObjectIsAMissWithWarning(t *testing.T) {
	dir := t.TempDir()
	var w warnings
	if err := os.MkdirAll(filepath.Join(dir, "ab"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "ab", "abc1.json"), []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, ok := (&DirCache{Dir: dir, Warn: w.warn}).Get("abc1"); ok || w.Len() == 0 {
		t.Errorf("hit=%v warning=%q", ok, w.String())
	}
}

func TestDirCacheNilWarnWriterIsSafe(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "ab"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "ab", "abc1.json"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, ok := (&DirCache{Dir: dir}).Get("abc1"); ok {
		t.Error("empty file was a hit")
	}
}

func TestDirCacheRejectsUnsafeKeys(t *testing.T) {
	dir := t.TempDir()
	c := &DirCache{Dir: dir}
	for _, k := range []string{"", "a", "ab", "../../etc", "ab/cd"} {
		if err := c.Put(k, domain.Verdict{}); err == nil {
			t.Errorf("Put(%q) accepted", k)
		}
		if _, ok := c.Get(k); ok {
			t.Errorf("Get(%q) hit", k)
		}
	}
}

func TestDirCachePutFailsWhenDirIsAFile(t *testing.T) {
	f := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(f, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := (&DirCache{Dir: f}).Put(key, domain.Verdict{}); err == nil {
		t.Error("expected an error")
	}
}

func TestDirCacheConcurrentWritesNeverCorrupt(t *testing.T) {
	dir := t.TempDir()
	var w warnings
	c := &DirCache{Dir: dir, Warn: w.warn}
	// Many writers on few keys, with readers racing them.
	const writers, keys = 16, 4
	var wg sync.WaitGroup
	for n := range writers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range 50 {
				k := fmt.Sprintf("ab%02d", i%keys)
				if err := c.Put(k, domain.Verdict{Killed: true, KilledBy: []domain.TestID{domain.TestID(fmt.Sprint(n))}}); err != nil {
					t.Error(err)
					return
				}
				if v, ok := c.Get(k); ok && !v.Killed {
					t.Errorf("torn read: %+v", v)
				}
			}
		}()
	}
	wg.Wait()
	if w.Len() != 0 {
		t.Errorf("a reader saw a corrupt entry: %q", w.String())
	}
	entries, _ := os.ReadDir(filepath.Join(dir, "ab"))
	if len(entries) != keys {
		t.Errorf("got %d files, want %d (temporary files left?)", len(entries), keys)
	}
}

type warnings struct {
	mu    sync.Mutex
	lines []string
}

func (w *warnings) warn(err error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.lines = append(w.lines, err.Error()+"\n")
}

func (w *warnings) String() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return strings.Join(w.lines, "")
}

func (w *warnings) Len() int { return len(w.String()) }

func TestDirCacheShortestKeyWorks(t *testing.T) {
	c := &DirCache{Dir: t.TempDir()}
	if err := c.Put("abc", domain.Verdict{Killed: true}); err != nil {
		t.Fatal(err)
	}
	if v, ok := c.Get("abc"); !ok || !v.Killed {
		t.Errorf("got %+v %v", v, ok)
	}
}

func TestDirCacheFailedPutLeavesNoTemporaryFile(t *testing.T) {
	dir := t.TempDir()
	// A directory where the entry should go makes the final rename fail.
	if err := os.MkdirAll(filepath.Join(dir, "ab", key+".json"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := (&DirCache{Dir: dir}).Put(key, domain.Verdict{}); err == nil {
		t.Fatal("expected an error")
	}
	entries, _ := os.ReadDir(filepath.Join(dir, "ab"))
	if len(entries) != 1 || entries[0].Name() != key+".json" {
		t.Errorf("leftovers: %v", entries)
	}
}

func TestDirCacheRoundTripsInvalid(t *testing.T) {
	c := &DirCache{Dir: t.TempDir()}
	if err := c.Put(key, domain.Verdict{Invalid: true}); err != nil {
		t.Fatal(err)
	}
	if got, ok := c.Get(key); !ok || !got.Invalid || got.Killed {
		t.Errorf("got %+v %v", got, ok)
	}
	if err := c.Put(key, domain.Verdict{Killed: true}); err != nil {
		t.Fatal(err)
	}
	if got, _ := c.Get(key); got.Invalid {
		t.Error("Invalid leaked into the next verdict")
	}
}

func TestDirCacheSchemaV1EntryIsAMiss(t *testing.T) {
	dir := t.TempDir()
	var w warnings
	if err := os.MkdirAll(filepath.Join(dir, "ab"), 0o700); err != nil {
		t.Fatal(err)
	}
	// What the previous version wrote: marker 1, no "invalid" field.
	old := `{"v":1,"killed":true,"killed_by":["t::a"]}`
	if err := os.WriteFile(filepath.Join(dir, "ab", key+".json"), []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, ok := (&DirCache{Dir: dir, Warn: w.warn}).Get(key); ok {
		t.Errorf("old-schema entry was a hit: %+v", got)
	}
}
