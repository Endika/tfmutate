package domain

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"strconv"
)

// cacheSchema versions the key layout: bump it when the meaning of a key or of
// a stored verdict changes, so that old entries are never reused.
// v2 added Verdict.Invalid.
const cacheSchema = "v2"

// Verdict is the cached result of running the suite against one mutant.
type Verdict struct {
	Killed   bool
	Invalid  bool // broken mutant: neither killed nor surviving
	KilledBy []string
}

// CacheContext is everything besides the mutant that decides a verdict.
type CacheContext struct {
	ModuleFingerprint string // content and paths of the module's files
	ToolVersion       string // terraform version
	Matrix            bool   // matrix mode runs every test in isolation
}

// CacheKey returns the hex sha256 of the schema version, the context and the
// mutant's file and mutated text. Every field is length-prefixed, so no two
// different inputs share the same byte stream.
func CacheKey(c CacheContext, m Mutant) string {
	h := sha256.New()
	for _, f := range []string{
		cacheSchema, c.ModuleFingerprint, c.ToolVersion, strconv.FormatBool(c.Matrix),
		m.File, m.MutatedText,
	} {
		_, _ = h.Write([]byte(strconv.Itoa(len(f)) + ":" + f))
	}
	return hex.EncodeToString(h.Sum(nil))
}

// VerdictCache stores verdicts by CacheKey. An unreadable entry is a miss; the
// adapter is responsible for telling the user.
type VerdictCache interface {
	Get(key string) (Verdict, bool)
	Put(key string, v Verdict) error
}

// ModuleFingerprinter hashes the files of a module that can affect a verdict.
type ModuleFingerprinter interface {
	Fingerprint(module string) (string, error)
}

// ToolVersioner reports the version of terraform in use.
type ToolVersioner interface {
	Version(ctx context.Context) (string, error)
}
