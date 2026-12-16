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
//
// A compact entry (no blank before the first "|") is cut at the first three
// "|", as always. A spaced entry ("module | file | mutant | line") is cut the
// same way unless that cut tears the mutant apart, which shows as a source
// line that starts with "|": the mutant holds a "|" (as in "|| -> &&" or
// "&& -> ||") and then ends at the first " | " that follows the file.
func splitEquivalent(raw string) ([]string, bool) {
	fields := strings.SplitN(raw, "|", 4)
	if len(fields) != 4 {
		return nil, false
	}
	spaced := strings.HasSuffix(fields[0], " ")
	if spaced && strings.HasPrefix(strings.TrimSpace(fields[3]), "|") {
		head := strings.SplitN(raw, "|", 3)
		if mutant, source, ok := strings.Cut(strings.TrimSpace(head[2]), " | "); ok {
			return []string{head[0], head[1], mutant, source}, true
		}
	}
	return fields, true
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
