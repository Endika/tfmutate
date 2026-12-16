package adapters

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/Endika/tfmutate/internal/domain"
)

// ParseEquivalents parses "module | file | mutant | source line  # reason"
// entries, cut at the first three " | ": a mutant description never holds one.
// Blank lines and full-line comments are ignored; the trailing
// "# reason" is documentation and not part of the key.
func ParseEquivalents(text string) (domain.Equivalents, error) {
	entries := domain.Equivalents{}
	for _, raw := range strings.Split(text, "\n") {
		raw = strings.TrimSuffix(raw, "\r")
		if strings.TrimSpace(raw) == "" || strings.HasPrefix(strings.TrimSpace(raw), "#") {
			continue
		}
		fields := strings.SplitN(raw, " | ", 4)
		if len(fields) != 4 {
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
