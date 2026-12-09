package config

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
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
security_attributes_extra = ["flag_a"]
`)
	c, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(c.Operators, []string{"core", "tags"}) ||
		c.TagPrefixes == nil || !reflect.DeepEqual(*c.TagPrefixes, []string{"x:", "y:"}) ||
		c.Equivalents != "eq/list.txt" || c.Timeout != "90s" ||
		!reflect.DeepEqual(c.SecurityAttributesExtra, []string{"flag_a"}) || c.Dir != dir {
		t.Fatalf("%+v", c)
	}
	if d, ok := c.TimeoutDuration(); !ok || d != 90*time.Second {
		t.Errorf("timeout %v %v", d, ok)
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
	if _, ok := absent.TimeoutDuration(); ok || absent.EquivalentsPath() != "" {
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
		"block":            {"\nthing {}\n", ":2", "thing"},
		"list of num":      {"tag_prefixes = [1, {}]\n", ":1", ""},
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
	if d, ok := c.TimeoutDuration(); err != nil || !ok || d != 0 {
		t.Fatalf("%v %v %v", d, ok, err)
	}
}

func TestLoadMissingFile(t *testing.T) {
	if _, err := Load(filepath.Join(t.TempDir(), "nope.hcl")); err == nil {
		t.Fatal("expected an error")
	}
}

func TestLoadOperatorsAbsentVersusEmpty(t *testing.T) {
	dir := t.TempDir()
	absent, err := Load(write(t, dir, "a.hcl", ""))
	if err != nil || absent.Operators != nil {
		t.Fatalf("absent: %+v %v", absent, err)
	}
	empty, err := Load(write(t, dir, "b.hcl", "operators = []\n"))
	if err != nil || empty.Operators == nil || len(empty.Operators) != 0 {
		t.Fatalf("empty: %+v %v", empty, err)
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
