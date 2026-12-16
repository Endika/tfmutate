package adapters

import (
	"path/filepath"
	"slices"
	"strings"
)

// layout is the source tree a workspace reproduces: the module and the local
// modules it calls, relative to their deepest common ancestor.
type layout struct {
	root      string   // deepest common ancestor
	moduleRel string   // the module's path relative to root
	copies    []string // directories to copy, none inside another
}

// planLayout resolves the module as the fingerprint does and finds what must
// sit next to it. Without local dependencies root is the module's parent.
func planLayout(abs string) (layout, error) {
	module, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return layout{}, err
	}
	deps, err := localDependencies(module)
	if err != nil {
		return layout{}, err
	}
	root := filepath.Dir(module)
	for _, dep := range deps {
		root = commonAncestor(root, dep)
	}
	rel, err := filepath.Rel(root, module)
	if err != nil {
		return layout{}, err
	}
	return layout{root: root, moduleRel: rel, copies: outermost(append(deps, module))}, nil
}

// commonAncestor returns the deepest directory containing both a and b.
func commonAncestor(a, b string) string {
	for !within(a, b) {
		a = filepath.Dir(a)
	}
	return a
}

// within reports whether path is dir or lies under it.
func within(dir, path string) bool {
	rel, err := filepath.Rel(dir, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// outermost drops every directory that lies inside another one of dirs.
func outermost(dirs []string) []string {
	slices.Sort(dirs)
	var kept []string
	for _, dir := range dirs {
		if !slices.ContainsFunc(kept, func(k string) bool { return within(k, dir) }) {
			kept = append(kept, dir)
		}
	}
	return kept
}
