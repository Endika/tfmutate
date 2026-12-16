package adapters

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/Endika/tfmutate/internal/domain"
)

// ParseEquivalents parses "module | file | mutant | source line  # reason"
// entries. Blank lines and full-line comments are ignored; the trailing
// "# reason" is documentation and not part of the key.
func ParseEquivalents(text string) (domain.Equivalents, error) {
	entries := domain.Equivalents{}
	for _, raw := range strings.Split(text, "\n") {
		raw = strings.TrimSuffix(raw, "\r")
		if strings.TrimSpace(raw) == "" || strings.HasPrefix(strings.TrimSpace(raw), "#") {
			continue
		}
		fields, ok := splitEquivalent(raw)
		if !ok {
			return nil, fmt.Errorf("malformed equivalents entry: %q", raw)
		}
		for i := range fields {
			fields[i] = strings.TrimSpace(fields[i])
		}
		source := fields[3]
		if i := strings.LastIndex(source, "  # "); i != -1 {
			source = strings.TrimSpace(source[:i])
		}
		entries[domain.EquivalentMutant{
			Module: fields[0], File: fields[1], Description: fields[2], SourceLine: source,
		}] = struct{}{}
	}
	return entries, nil
}

// splitEquivalent splits an entry into module, file, mutant and source line.
// The mutant may hold a "|" (as in "|| -> &&"): it ends at the first " | "
// that follows the file, and only without one does the next "|" end it.
func splitEquivalent(raw string) ([]string, bool) {
	head := strings.SplitN(raw, "|", 3)
	if len(head) != 3 {
		return nil, false
	}
	rest := strings.TrimSpace(head[2])
	mutant, source, ok := strings.Cut(rest, " | ")
	if !ok {
		mutant, source, ok = strings.Cut(rest, "|")
	}
	return []string{head[0], head[1], mutant, source}, ok
}

// EquivalentsFile loads declared equivalents from a file; a missing file is empty.
type EquivalentsFile struct{ Path string }

// Load implements domain.EquivalentsRepository.
func (f EquivalentsFile) Load() (domain.Equivalents, error) {
	b, err := os.ReadFile(f.Path)
	if errors.Is(err, os.ErrNotExist) {
		return domain.Equivalents{}, nil
	}
	if err != nil {
		return nil, err
	}
	return ParseEquivalents(string(b))
}
