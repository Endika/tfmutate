package main

import (
	"reflect"
	"testing"
	"time"

	tfconfig "github.com/Endika/tfmutate/internal/config"
	"github.com/Endika/tfmutate/internal/operators"
)

func TestSettingsPrecedence(t *testing.T) {
	prefixes := []string{"p:"}
	enabled := true
	fc := tfconfig.Config{
		Groups: []operators.Group{operators.GroupCore}, TagPrefixes: &prefixes, Equivalents: "e.txt", Timeout: 2 * time.Minute, TimeoutSet: true,
		OperatorOverrides: map[string]operators.Override{"flip_bool": {Enabled: &enabled}},
		Dir:               "/base",
	}
	s := settings{flags: config{Timeout: defaultTimeout()}, file: fc, filePath: "/base/.tfmutate.hcl"}
	if got := s.timeout(); got != 2*time.Minute {
		t.Errorf("file timeout not applied: %v", got)
	}
	if got := s.equivalentsPath(); got != "/base/e.txt" {
		t.Errorf("file equivalents not applied: %q", got)
	}
	if groups := s.groups(); !reflect.DeepEqual(groups, []operators.Group{operators.GroupCore}) {
		t.Errorf("file groups not applied: %v", groups)
	}

	s = settings{flags: config{
		Timeout: 5 * time.Second, TimeoutSet: true, Equivalents: "flag.txt", EquivalentsSet: true,
	}, file: fc}
	if s.timeout() != 5*time.Second || s.equivalentsPath() != "flag.txt" {
		t.Errorf("flags must win: %v, %q", s.timeout(), s.equivalentsPath())
	}
	s = settings{flags: config{EquivalentsSet: true}, file: fc}
	if got := s.equivalentsPath(); got != "" {
		t.Errorf("an explicit empty --equivalents must win: %q", got)
	}
	s = settings{flags: config{Timeout: 0, TimeoutSet: true}, file: fc}
	if got := s.timeout(); got != 0 {
		t.Errorf("an explicit --timeout 0 must win: %v", got)
	}
}

func TestSettingsGroups(t *testing.T) {
	file := tfconfig.Config{Groups: []operators.Group{operators.GroupSecurity}}
	tests := []struct {
		name string
		s    settings
		want []operators.Group
	}{
		{"default is core", settings{}, []operators.Group{operators.GroupCore}},
		{"file groups", settings{file: file},
			[]operators.Group{operators.GroupSecurity}},
		{"flag beats file",
			settings{flags: config{Groups: []operators.Group{operators.GroupTags}}, file: file},
			[]operators.Group{operators.GroupTags}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.s.groups(); !reflect.DeepEqual(got, tc.want) {
				t.Errorf("got %v; want %v", got, tc.want)
			}
		})
	}
}
