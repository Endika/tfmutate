package domain

import (
	"crypto/sha256"
	"encoding/hex"
	"strconv"
	"testing"
)

func TestCacheKeyChangesWithEveryField(t *testing.T) {
	base := CacheContext{ModuleFingerprint: "fp", ToolVersion: "1.9.0"}
	m := Mutant{File: "a.tf", MutatedText: "text"}
	key := CacheKey(base, m)
	if len(key) != 64 || key != CacheKey(base, m) {
		t.Fatalf("not a stable sha256 hex: %q", key)
	}
	variants := map[string]string{
		"fingerprint": CacheKey(CacheContext{ModuleFingerprint: "fp2", ToolVersion: "1.9.0"}, m),
		"version":     CacheKey(CacheContext{ModuleFingerprint: "fp", ToolVersion: "1.9.1"}, m),
		"matrix":      CacheKey(CacheContext{ModuleFingerprint: "fp", ToolVersion: "1.9.0", Matrix: true}, m),
		"file":        CacheKey(base, Mutant{File: "b.tf", MutatedText: "text"}),
		"text":        CacheKey(base, Mutant{File: "a.tf", MutatedText: "text2"}),
	}
	for name, v := range variants {
		if v == key {
			t.Errorf("key does not depend on %s", name)
		}
	}
}

func TestCacheKeyIgnoresFieldsThatDoNotAffectTheVerdict(t *testing.T) {
	c := CacheContext{ModuleFingerprint: "fp", ToolVersion: "v"}
	a := Mutant{File: "a.tf", MutatedText: "t", Line: 1, Description: "x", SourceLine: "y"}
	b := Mutant{File: "a.tf", MutatedText: "t", Line: 9, Description: "z", SourceLine: "w"}
	if CacheKey(c, a) != CacheKey(c, b) {
		t.Error("line, description and source line must not be part of the key")
	}
}

func TestCacheKeyFieldBoundariesAreUnambiguous(t *testing.T) {
	c := CacheContext{ModuleFingerprint: "fp", ToolVersion: "v"}
	if CacheKey(c, Mutant{File: "ab", MutatedText: "c"}) == CacheKey(c, Mutant{File: "a", MutatedText: "bc"}) {
		t.Error("moving a byte between file and text gives the same key")
	}
}

func TestReportCached(t *testing.T) {
	r := Report{Outcomes: []Outcome{{Cached: true}, {}, {Cached: true, Killed: true}}}
	if got := r.Cached(); len(got) != 2 || !got[0].Cached || !got[1].Killed {
		t.Errorf("got %+v", got)
	}
	if got := (Report{}).Cached(); len(got) != 0 {
		t.Errorf("got %+v", got)
	}
}

func TestCacheKeyIsNotTheSchemaV1Key(t *testing.T) {
	// Entries written before Verdict.Invalid existed used schema "v1"; their
	// keys must never be produced again.
	c := CacheContext{ModuleFingerprint: "fp", ToolVersion: "1"}
	m := Mutant{File: "a.tf", MutatedText: "t"}
	h := sha256.New()
	for _, f := range []string{"v1", c.ModuleFingerprint, c.ToolVersion, "false", m.File, m.MutatedText} {
		_, _ = h.Write([]byte(strconv.Itoa(len(f)) + ":" + f))
	}
	if CacheKey(c, m) == hex.EncodeToString(h.Sum(nil)) {
		t.Error("key still uses schema v1")
	}
}
