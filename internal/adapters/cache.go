package adapters

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
	"syscall"

	"github.com/Endika/tfmutate/internal/domain"
)

// DirCache stores one JSON file per verdict under Dir/<first two hex of the
// key>/<key>.json. Writes go through a temporary file in the same directory
// and a rename, so concurrent writers and processes never expose a partial
// entry. Use it through a pointer: it remembers that it already warned.
type DirCache struct {
	Dir string
	// Warn receives one line the first time an unreadable entry is met; nil is silent.
	Warn io.Writer

	warnOnce sync.Once
}

// verdictSchema marks entries this version wrote, so `null` or `{}` is not a verdict.
const verdictSchema = 2

type verdictFile struct {
	V        int             `json:"v"`
	Killed   bool            `json:"killed"`
	Invalid  bool            `json:"invalid"`
	KilledBy []domain.TestID `json:"killed_by"`
}

func (c *DirCache) path(key string) (string, bool) {
	if len(key) < 3 || filepath.Base(key) != key {
		return "", false
	}
	return filepath.Join(c.Dir, key[:2], key+".json"), true
}

// Get returns the cached verdict. A missing entry is a plain miss; a corrupt
// or unreadable one is a miss too, announced once per process.
func (c *DirCache) Get(key string) (domain.Verdict, bool) {
	p, ok := c.path(key)
	if !ok {
		return domain.Verdict{}, false
	}
	b, err := os.ReadFile(p)
	// A cache directory below a regular file is plain unusable: Put reports it.
	if os.IsNotExist(err) || errors.Is(err, syscall.ENOTDIR) {
		return domain.Verdict{}, false
	}
	var f verdictFile
	if err == nil {
		err = json.Unmarshal(b, &f)
		if err == nil && f.V != verdictSchema {
			err = errors.New("not a verdict entry")
		}
	}
	if err != nil {
		c.warnOnce.Do(func() {
			if c.Warn != nil {
				_, _ = fmt.Fprintf(c.Warn,
					"tfmutate: warning: ignoring unreadable cache entry %s: %v\n", p, err)
			}
		})
		return domain.Verdict{}, false
	}
	return domain.Verdict{Killed: f.Killed, Invalid: f.Invalid, KilledBy: f.KilledBy}, true
}

// Put stores the verdict atomically.
func (c *DirCache) Put(key string, v domain.Verdict) (err error) {
	p, ok := c.path(key)
	if !ok {
		return fmt.Errorf("invalid cache key %q", key)
	}
	dir := filepath.Dir(p)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	b, err := json.Marshal(verdictFile{
		V: verdictSchema, Killed: v.Killed, Invalid: v.Invalid, KilledBy: v.KilledBy,
	})
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			_ = os.Remove(tmp.Name())
		}
	}()
	if _, err = tmp.Write(b); err != nil {
		_ = tmp.Close()
		return err
	}
	if err = tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), p)
}
