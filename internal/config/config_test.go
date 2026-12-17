package config

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/Endika/tfmutate/internal/operators"
)

func write(t *testing.T, dir, name, content string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(p), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestFindTwoLevelsUp(t *testing.T) {
	root := t.TempDir()
	want := write(t, root, FileName, "")
	module := filepath.Join(root, "a", "b")
	if err := os.MkdirAll(module, 0o750); err != nil {
		t.Fatal(err)
	}
	got, ok, err := Find(module)
	if err != nil || !ok || got != want {
		t.Fatalf("got %q %v %v, want %q", got, ok, err, want)
	}
}

func TestFindPrefersNearest(t *testing.T) {
	root := t.TempDir()
	write(t, root, FileName, "")
	near := write(t, filepath.Join(root, "a"), FileName, "")
	got, ok, err := Find(filepath.Join(root, "a", "m"))
	if err != nil || !ok || got != near {
		t.Fatalf("got %q %v %v, want %q", got, ok, err, near)
	}
}

func TestFindAbsent(t *testing.T) {
	// The temp dir has no config above it unless the machine has one at /tmp or /.
	if _, ok, _ := Find("/"); ok {
		t.Skip("a config file exists at the filesystem root")
	}
	if _, ok, err := Find(t.TempDir()); ok || err != nil {
		t.Fatalf("ok=%v err=%v", ok, err)
	}
}

func TestFindReportsUnreadablePath(t *testing.T) {
	file := write(t, t.TempDir(), "plain", "x")
	if _, ok, err := Find(filepath.Join(file, "sub")); ok || err == nil {
		t.Fatalf("ok=%v err=%v", ok, err)
	}
}

func TestLoadAllFields(t *testing.T) {
	dir := t.TempDir()
	p := write(t, dir, FileName, `
operators    = ["core", "tags"]
tag_prefixes = ["x:", "y:"]
equivalents  = "eq/list.txt"
timeout      = "90s"
`)
	c, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(c.Groups, []operators.Group{operators.GroupCore, operators.GroupTags}) ||
		c.TagPrefixes == nil || !reflect.DeepEqual(*c.TagPrefixes, []string{"x:", "y:"}) ||
		c.Equivalents != "eq/list.txt" || c.Timeout != 90*time.Second ||
		c.Dir != dir {
		t.Fatalf("%+v", c)
	}
	if !c.TimeoutSet {
		t.Error("timeout not marked as set")
	}
	if got, want := c.EquivalentsPath(), filepath.Join(dir, "eq", "list.txt"); got != want {
		t.Errorf("equivalents %q, want %q", got, want)
	}
}

func TestLoadTagPrefixesAbsentVersusEmpty(t *testing.T) {
	dir := t.TempDir()
	absent, err := Load(write(t, dir, "a.hcl", ""))
	if err != nil || absent.TagPrefixes != nil {
		t.Fatalf("absent: %+v %v", absent, err)
	}
	empty, err := Load(write(t, dir, "b.hcl", "tag_prefixes = []\n"))
	if err != nil || empty.TagPrefixes == nil || len(*empty.TagPrefixes) != 0 {
		t.Fatalf("empty: %+v %v", empty, err)
	}
	if absent.TimeoutSet || absent.EquivalentsPath() != "" {
		t.Error("unset fields must report not set")
	}
}

func TestLoadAbsolutePathKept(t *testing.T) {
	c := Config{Equivalents: "/abs/e.txt", Dir: "/d"}
	if c.EquivalentsPath() != "/abs/e.txt" {
		t.Errorf("%q", c.EquivalentsPath())
	}
}

func TestLoadErrorsNameFileAndLine(t *testing.T) {
	cases := map[string]struct{ src, line, text string }{
		"unknown field":    {"timeout = \"1s\"\nbogus = 1\n", ":2", "bogus"},
		"wrong type":       {"operators = \"core\"\n", ":1", ""},
		"bad timeout":      {"\n\ntimeout = \"soon\"\n", ":3", "timeout"},
		"negative timeout": {"\ntimeout = \"-5s\"\n", ":2", "negative"},
		"syntax":           {"timeout = \n", ":1", ""},
		"fail_under high":  {"\nfail_under = 100.5\n", ":2", "between 0 and 100"},
		"fail_under type":  {"fail_under = \"high\"\n", ":1", ""},
		"unknown block":    {"\nfoo {}\n", ":2", "foo"},
		"block no label":   {"\noperator {}\n", ":2", "one label"},
		"block two labels": {"\noperator \"flip_bool\" \"x\" {}\n", ":2", "one label"},
		"unknown operator": {"\noperator \"nope\" {}\n", ":2", "flip_bool, flip_bool_extended, remove_kms"},
		"unknown attribute": {"operator \"flip_bool\" {\n  enabled = true\n  bogus = 1\n}\n", ":3",
			"valid: enabled, attributes, attributes_extra"},
		"list not supported":       {"operator \"flip_bool\" {\n  functions = [\"x\"]\n}\n", ":2", "valid: enabled, attributes"},
		"extra not supported":      {"operator \"remove_kms\" {\n\n  blocks_extra = [\"x\"]\n}\n", ":3", "valid: enabled, attributes"},
		"enabled wrong type":       {"operator \"flip_bool\" {\n  enabled = \"yes\"\n}\n", ":2", ""},
		"list wrong type":          {"operator \"flip_bool\" {\n  attributes = \"a\"\n}\n", ":2", ""},
		"list of numbers":          {"operator \"flip_bool\" {\n  attributes = [1, {}]\n}\n", ":2", ""},
		"nested block":             {"operator \"flip_bool\" {\n  inner {}\n}\n", ":2", "inner"},
		"duplicate operator block": {"operator \"flip_bool\" {}\n\noperator \"flip_bool\" {}\n", ":3", "twice"},
		"swaps not a list":         {"operator \"value_swap\" {\n  swaps = \"x\"\n}\n", ":2", "list of {attribute"},
		"swaps item not object":    {"operator \"value_swap\" {\n  swaps = [\"x\"]\n}\n", ":2", "object"},
		"swaps missing key": {"operator \"value_swap\" {\n  swaps = [{ attribute = \"a\", from = \"b\" }]\n}\n", ":2",
			`missing the key "to"`},
		"swaps extra key": {"operator \"value_swap\" {\n  swaps = [{ attribute = \"a\", from = \"b\", to = \"c\", why = \"d\" }]\n}\n", ":2",
			`unknown key "why"`},
		"swaps value not string":    {"operator \"value_swap\" {\n  swaps = [{ attribute = \"a\", from = [1], to = \"c\" }]\n}\n", ":2", ""},
		"swaps in operator without": {"operator \"flip_bool\" {\n  swaps = []\n}\n", ":2", "valid: enabled, attributes"},
		"strings list in swaps":     {"operator \"value_swap\" {\n  attributes = [\"a\"]\n}\n", ":2", "valid: enabled, swaps"},
		"list of num":               {"tag_prefixes = [1, {}]\n", ":1", ""},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			p := write(t, t.TempDir(), FileName, c.src)
			_, err := Load(p)
			if err == nil || !strings.Contains(err.Error(), p+c.line) || !strings.Contains(err.Error(), c.text) {
				t.Fatalf("want %s%s, got %v", p, c.line, err)
			}
		})
	}
}

func TestLoadReportsTheFirstErrorInSourceOrder(t *testing.T) {
	src := "a1 = 1\na2 = 1\na3 = 1\na4 = 1\na5 = 1\na6 = 1\na7 = 1\na8 = 1\n"
	p := write(t, t.TempDir(), FileName, src)
	for range 20 { // map order is random: one run could pass by luck
		if _, err := Load(p); err == nil || !strings.Contains(err.Error(), p+":1") {
			t.Fatalf("got %v", err)
		}
	}
}

func TestLoadZeroTimeoutMeansNoLimit(t *testing.T) {
	c, err := Load(write(t, t.TempDir(), FileName, "timeout = \"0s\"\n"))
	if err != nil || !c.TimeoutSet || c.Timeout != 0 {
		t.Fatalf("%v %v %v", c.Timeout, c.TimeoutSet, err)
	}
}

func TestLoadMissingFile(t *testing.T) {
	if _, err := Load(filepath.Join(t.TempDir(), "nope.hcl")); err == nil {
		t.Fatal("expected an error")
	}
}

func TestLoadOperators(t *testing.T) {
	absent, err := Load(write(t, t.TempDir(), "a.hcl", ""))
	if err != nil || absent.Groups != nil {
		t.Fatalf("absent: %+v %v", absent, err)
	}
	all, err := Load(write(t, t.TempDir(), "b.hcl", `operators = ["tags", "all"]`+"\n"))
	if err != nil || len(all.Groups) != 6 || all.Groups[0] != operators.GroupTags {
		t.Fatalf("all: %+v %v", all, err)
	}
}

func TestLoadRejectsBadOperators(t *testing.T) {
	tests := map[string]struct{ src, want string }{
		"empty list":   {"operators = []\n", "c.hcl:1: operators must not be empty"},
		"comma list":   {"\noperators = [\"core\",\n  \"core,security\"]\n", `c.hcl:3: operators: "core,security" must be one group name`},
		"unknown name": {"operators = [\n  \"bogus\"]\n", `c.hcl:2: unknown operator group "bogus"`},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			_, err := Load(write(t, t.TempDir(), "c.hcl", tc.src))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v, want %q", err, tc.want)
			}
		})
	}
}

func TestLoadRejectsBadTagPrefixes(t *testing.T) {
	for name, val := range map[string]string{"empty": `[""]`, "no colon": `["a:", "acme"]`} {
		_, err := Load(write(t, t.TempDir(), "c.hcl", "\ntag_prefixes = "+val+"\n"))
		if err == nil || !strings.Contains(err.Error(), "c.hcl:2") || !strings.Contains(err.Error(), "tag_prefixes") {
			t.Errorf("%s: err %v, want file:line naming tag_prefixes", name, err)
		}
	}
}

func TestLoadOperatorBlocks(t *testing.T) {
	p := write(t, t.TempDir(), FileName, `
operator "remove_validation" {
  enabled = false
}
operator "flip_bool" {
  enabled          = true
  attributes       = []
  attributes_extra = ["a", "b"]
}
operator "negate_call" {
  functions_extra = ["x"]
}
operator "value_swap" {
  swaps       = [{ attribute = "sse_algorithm", from = "aws:kms", to = "AES256" }]
  swaps_extra = [{ attribute = "x", from = "y", to = "z" }]
}
`)
	c, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	no, yes := false, true
	swaps := []operators.Swap{{Attr: "sse_algorithm", From: "aws:kms", To: "AES256"}}
	want := map[string]operators.Override{
		"remove_validation": {Enabled: &no},
		"flip_bool": {
			Enabled: &yes, Lists: map[string][]string{"attributes": {}},
			Extra: map[string][]string{"attributes": {"a", "b"}},
		},
		"negate_call": {Extra: map[string][]string{"functions": {"x"}}},
		"value_swap":  {Swaps: &swaps, SwapsExtra: []operators.Swap{{Attr: "x", From: "y", To: "z"}}},
	}
	if !reflect.DeepEqual(c.OperatorOverrides, want) {
		t.Fatalf("got %+v\nwant %+v", c.OperatorOverrides, want)
	}
	if c.OperatorOverrides["flip_bool"].Lists["attributes"] == nil {
		t.Error("an explicit empty list must stay distinct from absent")
	}
}

func TestLoadReportsTheFirstErrorAcrossBlocksAndAttributes(t *testing.T) {
	p := write(t, t.TempDir(), FileName, "operator \"nope\" {}\nbogus = 1\n")
	if _, err := Load(p); err == nil || !strings.Contains(err.Error(), p+":1") {
		t.Fatalf("got %v", err)
	}
}

func TestLoadAcceptsLiteralsOnly(t *testing.T) {
	cases := map[string]struct{ src, line, text string }{
		"for in a top attribute": {"operators = [for x in [\"core\"] : x]\n", ":1", "found a for expression"},
		"nested for":             {"\n\ntag_prefixes = [for a in [for b in [1] : b] : a]\n", ":3", "found a for expression"},
		"interpolation":          {"equivalents = \"${var.x}.txt\"\n", ":1", "found a reference"},
		"reference":              {"timeout = var.t\n", ":1", "found a reference"},
		"function call":          {"equivalents = upper(\"a\")\n", ":1", "found a function call"},
		"operator":               {"timeout = 1 + 2\n", ":1", "found an operator"},
		"conditional":            {"timeout = true ? \"1s\" : \"2s\"\n", ":1", "found a conditional"},
		"for in a block": {"operator \"flip_bool\" {\n  attributes = [for x in [\"a\"] : x]\n}\n", ":2",
			"found a for expression"},
		"function in a swap": {"operator \"value_swap\" {\n  swaps = [{ attribute = \"a\", from = upper(\"b\"), to = \"c\" }]\n}\n", ":2",
			"found a function call"},
		"computed key":   {"operator \"value_swap\" {\n  swaps = [{ (var.k) = \"a\" }]\n}\n", ":2", "found a parenthesized expression"},
		"null":           {"timeout = null\n", ":1", "null is not allowed"},
		"null list":      {"operator \"flip_bool\" {\n  attributes = null\n}\n", ":2", "null is not allowed"},
		"null swaps":     {"operator \"value_swap\" {\n  swaps = null\n}\n", ":2", "null is not allowed"},
		"null enabled":   {"operator \"flip_bool\" {\n  enabled = null\n}\n", ":2", "null is not allowed"},
		"numeric key":    {"operator \"value_swap\" {\n  swaps = [{ 1 = \"a\" }]\n}\n", ":2", "found a number"},
		"repeated key":   {"operator \"value_swap\" {\n  swaps = [{ attribute = \"a\", \"attribute\" = \"b\" }]\n}\n", ":2", `key "attribute" is set twice`},
		"unknown quoted": {"operator \"value_swap\" {\n  swaps = [{ \"why\" = \"a\" }]\n}\n", ":2", `unknown key "why"`},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			p := write(t, t.TempDir(), FileName, c.src)
			_, err := Load(p)
			if err == nil || !strings.Contains(err.Error(), p+c.line) || !strings.Contains(err.Error(), c.text) {
				t.Fatalf("want %s%s %q, got %v", p, c.line, c.text, err)
			}
		})
	}
	// Plain literals keep working, and a literal-only template is just a string.
	ok := `
operators = ["core"]
equivalents = "a${"b"}.txt"
timeout = "5s"
operator "value_swap" {
  swaps = [{ "attribute" = "a", from = "b", "to" = "c" }]
}
`
	c, err := Load(write(t, t.TempDir(), FileName, ok))
	if err != nil || c.Equivalents != "ab.txt" {
		t.Fatalf("%+v %v", c, err)
	}
	if got := *c.OperatorOverrides["value_swap"].Swaps; !reflect.DeepEqual(got, []operators.Swap{{Attr: "a", From: "b", To: "c"}}) {
		t.Errorf("quoted keys must work like bare ones: %v", got)
	}
}

func TestLoadNestedForExpressionsAreRejectedFast(t *testing.T) {
	src := "tag_prefixes = " + strings.Repeat("[for x in ", 40) + "[1]" + strings.Repeat(" : x]", 40) + "\n"
	start := time.Now()
	if _, err := Load(write(t, t.TempDir(), FileName, src)); err == nil || !strings.Contains(err.Error(), "for expression") {
		t.Fatalf("got %v", err)
	}
	if time.Since(start) > 2*time.Second {
		t.Errorf("took %v: the expression must not be evaluated", time.Since(start))
	}
}

func TestLoadRefusesAFileOverOneMiB(t *testing.T) {
	big := "# " + strings.Repeat("x", 1<<20) + "\n"
	p := write(t, t.TempDir(), FileName, big)
	if _, err := Load(p); err == nil || !strings.Contains(err.Error(), p) || !strings.Contains(err.Error(), "larger than") {
		t.Fatalf("got %v", err)
	}
	exact := "#" + strings.Repeat("x", 1<<20-2) + "\n" // exactly 1 MiB
	if _, err := Load(write(t, t.TempDir(), FileName, exact)); err != nil {
		t.Fatalf("a file of exactly 1 MiB must load: %v", err)
	}
}

func TestLoadFailUnderAbsentVersusSet(t *testing.T) {
	dir := t.TempDir()
	absent, err := Load(write(t, dir, "a.hcl", "timeout = \"1s\"\n"))
	if err != nil || absent.FailUnder != nil {
		t.Fatalf("absent: %v %v", absent.FailUnder, err)
	}
	for src, want := range map[string]float64{"fail_under = 80\n": 80, "fail_under = 0\n": 0, "fail_under = 99.5\n": 99.5, "fail_under = 100\n": 100} {
		c, err := Load(write(t, dir, "b.hcl", src))
		if err != nil || c.FailUnder == nil || *c.FailUnder != want {
			t.Errorf("%q: %v %v", src, c.FailUnder, err)
		}
	}
}
