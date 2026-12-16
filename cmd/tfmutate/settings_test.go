package main

import (
	"reflect"
	"strings"
	"testing"
	"time"

	tfconfig "github.com/Endika/tfmutate/internal/config"
	"github.com/Endika/tfmutate/internal/operators"
)

func TestSettingsPrecedence(t *testing.T) {
	prefixes := []string{"p:"}
	enabled := true
	fc := tfconfig.Config{
		Groups: []string{"core"}, TagPrefixes: &prefixes, Equivalents: "e.txt", Timeout: 2 * time.Minute, TimeoutSet: true,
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
	groups, err := s.groups()
	if err != nil || !reflect.DeepEqual(groups, []operators.Group{operators.GroupCore}) {
		t.Errorf("file groups not applied: %v, %v", groups, err)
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
	file := tfconfig.Config{Groups: []string{"security"}}
	tests := []struct {
		name    string
		s       settings
		want    []operators.Group
		wantErr string
	}{
		{"default is core", settings{}, []operators.Group{operators.GroupCore}, ""},
		{"file groups", settings{file: file},
			[]operators.Group{operators.GroupSecurity}, ""},
		{"flag beats file",
			settings{flags: config{OperatorsSet: true, OperatorsSpec: "tags"}, file: file},
			[]operators.Group{operators.GroupTags}, ""},
		{"empty file list is an error naming the file",
			settings{file: tfconfig.Config{Groups: []string{}}, filePath: "/m/.tfmutate.hcl"},
			nil, "/m/.tfmutate.hcl: "},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := tc.s.groups()
			if tc.wantErr != "" {
				if err == nil || !strings.HasPrefix(err.Error(), tc.wantErr) {
					t.Fatalf("want error starting %q, got %v", tc.wantErr, err)
				}
				return
			}
			if err != nil || !reflect.DeepEqual(got, tc.want) {
				t.Errorf("got %v, %v; want %v", got, err, tc.want)
			}
		})
	}
}
