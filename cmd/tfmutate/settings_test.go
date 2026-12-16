package main

import (
	"reflect"
	"testing"
	"time"

	tfconfig "github.com/Endika/tfmutate/internal/config"
	"github.com/Endika/tfmutate/internal/operators"
)

func TestMergeFilePrecedence(t *testing.T) {
	prefixes := []string{"p:"}
	enabled := true
	fc := tfconfig.Config{
		Groups: []string{"core"}, TagPrefixes: &prefixes, Equivalents: "e.txt", Timeout: "2m",
		OperatorOverrides:                 map[string]operators.Override{"flip_bool": {Enabled: &enabled}},
		DeprecatedSecurityAttributesExtra: true, Dir: "/base",
	}
	got := mergeFile(config{Timeout: defaultTimeout()}, fc)
	if got.Timeout != 2*time.Minute || got.Equivalents != "/base/e.txt" ||
		!reflect.DeepEqual(got.Groups, []string{"core"}) || got.TagPrefixes != &prefixes ||
		!reflect.DeepEqual(got.OperatorOverrides, fc.OperatorOverrides) ||
		!got.DeprecatedSecurityAttributesExtra {
		t.Errorf("file values not applied: %+v", got)
	}
	got = mergeFile(config{Timeout: 5 * time.Second, TimeoutSet: true, Equivalents: "flag.txt", EquivalentsSet: true}, fc)
	if got.Timeout != 5*time.Second || got.Equivalents != "flag.txt" {
		t.Errorf("flags must win: %+v", got)
	}
	got = mergeFile(config{EquivalentsSet: true}, fc)
	if got.Equivalents != "" {
		t.Errorf("an explicit empty --equivalents must win: %+v", got)
	}
	got = mergeFile(config{Timeout: 0, TimeoutSet: true}, fc)
	if got.Timeout != 0 {
		t.Errorf("an explicit --timeout 0 must win: %+v", got)
	}
}
