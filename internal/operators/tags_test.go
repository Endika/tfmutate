package operators_test

import (
	"reflect"
	"testing"

	"github.com/Endika/tfmutate/internal/operators"
)

var acme = operators.TagRemoval{Prefixes: []string{"acme:"}}

func TestTagRemovalContexts(t *testing.T) {
	t.Run("every element of a literal object inside merge in tags", func(t *testing.T) {
		src := "resource \"x\" \"y\" {\n  tags = merge(local.t, {\n    Name = \"n\"\n    Team = var.team\n  })\n}\n"
		check(t, operators.TagRemoval{}, src, []want{
			{"remove tag Name", "resource \"x\" \"y\" {\n  tags = merge(local.t, {\n    Team = var.team\n  })\n}\n", "Name = \"n\"", 3},
			{"remove tag Team", "resource \"x\" \"y\" {\n  tags = merge(local.t, {\n    Name = \"n\"\n  })\n}\n", "Team = var.team", 4},
		})
	})
	t.Run("default_tags and tags_all", func(t *testing.T) {
		src := "provider \"aws\" {\n  default_tags {\n    tags = {\n      \"Env\" = \"p\"\n    }\n  }\n}\nr \"a\" \"b\" {\n  tags_all = { K = 1 }\n}\n"
		check(t, operators.TagRemoval{}, src, []want{
			{"remove tag Env", "provider \"aws\" {\n  default_tags {\n    tags = {\n    }\n  }\n}\nr \"a\" \"b\" {\n  tags_all = { K = 1 }\n}\n", "\"Env\" = \"p\"", 4},
			{"remove tag K", "provider \"aws\" {\n  default_tags {\n    tags = {\n      \"Env\" = \"p\"\n    }\n  }\n}\nr \"a\" \"b\" {\n  tags_all = {  }\n}\n", "tags_all = { K = 1 }", 9},
		})
	})
	t.Run("objects outside tags contexts need a prefix", func(t *testing.T) {
		src := "locals {\n  other = { Name = \"n\" }\n  t     = merge({ Name = 1 }, {})\n  tag_set = toset([\"Name\"])\n}\n"
		check(t, operators.TagRemoval{}, src, nil)
	})
	t.Run("non-literal tags values are not touched", func(t *testing.T) {
		check(t, operators.TagRemoval{}, "r \"a\" \"b\" {\n  tags = var.tags\n  tags_all = merge(var.a, var.b)\n}\n", nil)
	})
	t.Run("non-literal key is described by its expression", func(t *testing.T) {
		src := "r \"a\" \"b\" {\n  tags = {\n    (var.k) = 1\n  }\n}\n"
		check(t, operators.TagRemoval{}, src, []want{{"remove tag (var.k)", "r \"a\" \"b\" {\n  tags = {\n  }\n}\n", "(var.k) = 1", 3}})
	})
}

func TestTagRemovalPrefixes(t *testing.T) {
	t.Run("object element in locals, anywhere", func(t *testing.T) {
		src := "locals {\n  t = { \"acme:owner\" = var.x }\n}\n"
		check(t, acme, src, []want{{"remove tag acme:owner", "locals {\n  t = {  }\n}\n", "t = { \"acme:owner\" = var.x }", 2}})
	})
	t.Run("tuple strings inside toset", func(t *testing.T) {
		src := "locals {\n  s = toset([\"acme:segment\", \"acme:backup-policy\", \"other\"])\n}\n"
		check(t, acme, src, []want{
			{"remove tag acme:segment", "locals {\n  s = toset([\"acme:backup-policy\", \"other\"])\n}\n", "s = toset([\"acme:segment\", \"acme:backup-policy\", \"other\"])", 2},
			{"remove tag acme:backup-policy", "locals {\n  s = toset([\"acme:segment\", \"other\"])\n}\n", "s = toset([\"acme:segment\", \"acme:backup-policy\", \"other\"])", 2},
		})
	})
	t.Run("multi-line tuple removes the whole line", func(t *testing.T) {
		src := "locals {\n  s = [\n    \"acme:a\", # why\n    \"b\",\n  ]\n}\n"
		check(t, acme, src, []want{{"remove tag acme:a", "locals {\n  s = [\n    \"b\",\n  ]\n}\n", "\"acme:a\", # why", 3}})
	})
	t.Run("other prefixes and non-string elements are ignored", func(t *testing.T) {
		src := "locals {\n  a = [\"xacme:a\", var.x, \"acme:${var.y}\"]\n  b = { \"other:k\" = 1, acme = 2 }\n}\n"
		check(t, acme, src, nil)
	})
	t.Run("empty prefix matches nothing", func(t *testing.T) {
		check(t, operators.TagRemoval{Prefixes: []string{""}}, "a = [\"x\"]\nb = { k = 1 }\n", nil)
	})
}

func TestTagRemovalRanges(t *testing.T) {
	t.Run("last element of a one-line object still parses", func(t *testing.T) {
		check(t, acme, "a = { \"acme:x\" = 1 }\n", []want{{"remove tag acme:x", "a = {  }\n", "a = { \"acme:x\" = 1 }", 1}})
	})
	t.Run("last element of a one-line tuple still parses", func(t *testing.T) {
		check(t, acme, "a = [\"acme:a\"]\n", []want{{"remove tag acme:a", "a = []\n", "a = [\"acme:a\"]", 1}})
	})
	t.Run("comma-separated elements on one line: only that one and its comma", func(t *testing.T) {
		check(t, acme, "a = { x = 1, \"acme:b\" = 2, c = 3 }\n", []want{{"remove tag acme:b", "a = { x = 1, c = 3 }\n", "a = { x = 1, \"acme:b\" = 2, c = 3 }", 1}})
	})
	t.Run("blanks before the comma go with it", func(t *testing.T) {
		check(t, acme, "a = { \"acme:b\" = 2 \t, c = 3 }\n", []want{{"remove tag acme:b", "a = { c = 3 }\n", "a = { \"acme:b\" = 2 \t, c = 3 }", 1}})
	})
	t.Run("last of several on one line keeps the previous comma", func(t *testing.T) {
		check(t, acme, "a = { x = 1, \"acme:b\" = 2 }\n", []want{{"remove tag acme:b", "a = { x = 1,  }\n", "a = { x = 1, \"acme:b\" = 2 }", 1}})
	})
	t.Run("element that shares its line with the opening brace", func(t *testing.T) {
		check(t, acme, "a = { \"acme:b\" = 2,\n  c = 3 }\n", []want{{"remove tag acme:b", "a = { \n  c = 3 }\n", "a = { \"acme:b\" = 2,", 1}})
	})
	t.Run("multi-line value and trailing comma", func(t *testing.T) {
		src := "a = {\n  \"acme:m\" = {\n    x = 1\n  },\n  c = 3\n}\n"
		check(t, acme, src, []want{{"remove tag acme:m", "a = {\n  c = 3\n}\n", "\"acme:m\" = {", 2}})
	})
	t.Run("comment after the element goes with its line", func(t *testing.T) {
		src := "a = {\n  \"acme:m\" = 1 // why\n  c = 3\n}\n"
		check(t, acme, src, []want{{"remove tag acme:m", "a = {\n  c = 3\n}\n", "\"acme:m\" = 1 // why", 2}})
	})
	t.Run("block comment after the element stays", func(t *testing.T) {
		src := "a = {\n  \"acme:m\" = 1 /* why */\n  c = 3\n}\n"
		check(t, acme, src, []want{{"remove tag acme:m", "a = {\n   /* why */\n  c = 3\n}\n", "\"acme:m\" = 1 /* why */", 2}})
	})
	t.Run("last line without newline", func(t *testing.T) {
		check(t, acme, "a = [\n  \"acme:a\"\n]", []want{{"remove tag acme:a", "a = [\n]", "\"acme:a\"", 2}})
	})
}

func TestTagRemovalDedupesByRange(t *testing.T) {
	src := "r \"a\" \"b\" {\n  tags = merge(local.t, {\n    \"acme:x\" = 1\n    Name    = \"n\"\n  })\n}\n"
	// The acme:x element matches the tags context and the prefix rule: one mutant.
	check(t, acme, src, []want{
		{"remove tag acme:x", "r \"a\" \"b\" {\n  tags = merge(local.t, {\n    Name    = \"n\"\n  })\n}\n", "\"acme:x\" = 1", 3},
		{"remove tag Name", "r \"a\" \"b\" {\n  tags = merge(local.t, {\n    \"acme:x\" = 1\n  })\n}\n", "Name    = \"n\"", 4},
	})
}

func TestTagRemovalNestedCandidatesAreSeparate(t *testing.T) {
	src := "a = {\n  \"acme:o\" = {\n    \"acme:i\" = 1\n  }\n}\n"
	check(t, acme, src, []want{
		{"remove tag acme:o", "a = {\n}\n", "\"acme:o\" = {", 2},
		{"remove tag acme:i", "a = {\n  \"acme:o\" = {\n  }\n}\n", "\"acme:i\" = 1", 3},
	})
}

func TestTagRemovalReportsParseErrors(t *testing.T) {
	if _, err := acme.Mutate("bad.tf", []byte("x {")); err == nil {
		t.Error("want an error for invalid HCL")
	}
}

func TestTagsGroupUsesPrefixes(t *testing.T) {
	ops := operators.ForGroups([]operators.Group{operators.GroupTags}, operators.Options{TagPrefixes: []string{"acme:"}})
	ms, err := operators.GenerateMutants(map[string][]byte{"main.tf": []byte("a = [\"acme:a\", \"b\"]\n")}, ops)
	if err != nil || len(ms) != 1 || ms[0].MutatedText != "a = [\"b\"]\n" {
		t.Fatalf("got %v, %v", ms, err)
	}
	assertParse(t, ms)
}

func TestDetectTagPrefixes(t *testing.T) {
	str := func(m map[string]string) map[string][]byte {
		out := map[string][]byte{}
		for k, v := range m {
			out[k] = []byte(v)
		}
		return out
	}
	tests := []struct {
		name         string
		files, tests map[string]string
		want         []string
	}{
		{"from a test", nil, map[string]string{"a.tftest.hcl": "run \"r\" {\n  variables = {\n    tags = { \"acme:owner\" = \"x\" }\n  }\n}\n"}, []string{"acme:"}},
		{"from a tag-named attribute in a variables block", nil, map[string]string{"a.tftest.hcl": "variables {\n  Extra_Tags = { \"acme:o\" = 1 }\n  extra = 1\n}\n"}, []string{"acme:"}},
		{"from merge under a tag-named key", nil, map[string]string{"a.tftest.hcl": "run \"r\" {\n  variables = {\n    additional_tags = merge(var.x, { \"acme:y\" = 1 })\n  }\n}\n"}, []string{"acme:"}},
		{"IAM conditions and actions in tests are not tags", nil, map[string]string{"a.tftest.hcl": "run \"r\" {\n  variables = {\n    Condition = { StringEquals = { \"kms:ViaService\" = \"x\" } }\n    actions = [\"kms:Decrypt\"]\n    other = { \"s3:prefix\" = 1 }\n  }\n}\n"}, []string{}},
		{"non-literal tag values in tests are ignored", nil, map[string]string{"a.tftest.hcl": "variables {\n  tags = var.t\n  other = { k = { \"deep:x\" = 1 } }\n}\n"}, []string{}},
		{"objects nested in a tag-named value count", nil, map[string]string{"a.tftest.hcl": "variables {\n  tags = { additional = { \"acme:x\" = 1 } }\n}\n"}, []string{"acme:"}},
		{"from default_tags", map[string]string{"main.tf": "provider \"aws\" {\n  default_tags {\n    tags = {\n      \"zeta:a\" = 1\n    }\n  }\n}\n"}, nil, []string{"zeta:"}},
		{"from tags and merge, sorted and unique", map[string]string{"main.tf": "r \"a\" \"b\" {\n  tags = merge(var.t, { \"b:x\" = 1, \"a:y\" = 2, \"a:z\" = 3 })\n}\n"}, nil, []string{"a:", "b:"}},
		{"aws is ignored in any case", map[string]string{"main.tf": "r \"a\" \"b\" {\n  tags = { \"aws:x\" = 1, \"AWS:y\" = 2, \"acme:z\" = 3 }\n}\n"}, nil, []string{"acme:"}},
		{"no tags no prefixes", map[string]string{"main.tf": "locals {\n  a = { \"acme:x\" = 1 }\n}\nr \"a\" \"b\" {\n  tags = { Name = \"n\" }\n}\n"}, map[string]string{"a.tftest.hcl": "run \"r\" {\n  variables = { n = \"x\" }\n}\n"}, []string{}},
		{"keys must have exactly one colon and a name", map[string]string{"main.tf": "r \"a\" \"b\" {\n  tags = {\n    \"arn:aws:s3:::b\" = 1\n    \"acme:\" = 2\n    \":x\" = 3\n    \"a b:c\" = 4\n    \"ok_1.x-y:name\" = 5\n  }\n}\n"}, nil, []string{"ok_1.x-y:"}},
		{"values and non-literal keys do not count", map[string]string{"main.tf": "r \"a\" \"b\" {\n  tags = { k = \"acme:v\", (var.x) = 1, \"acme:${var.y}\" = 2 }\n}\n"}, nil, []string{}},
		{"unparseable files are skipped", map[string]string{"a.tf": "x {", "b.tf": "r \"a\" \"b\" {\n  tags = { \"acme:x\" = 1 }\n}\n"}, map[string]string{"a.tftest.hcl": "run {", "b.tftest.hcl": "run \"r\" {\n  tags = { \"zeta:y\" = 1 }\n}\n"}, []string{"acme:", "zeta:"}},
	}
	for _, tc := range tests {
		got := operators.DetectTagPrefixes(str(tc.files), str(tc.tests))
		if len(got) == 0 && len(tc.want) == 0 {
			continue
		}
		if !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s: got %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestTagRemovalSkipsUnparseableLayouts(t *testing.T) {
	for name, src := range map[string]string{
		"leading comma":            "a = [\n  \"acme:a\"\n  , \"b\"\n]\n",
		"comment before the comma": "a = [\"acme:a\" /* x */, \"b\"]\n",
	} {
		ms := mutate(t, acme, src)
		assertParse(t, ms) // whatever is emitted must parse
		for _, m := range ms {
			if m.MutatedText == "" {
				t.Errorf("%s: empty mutant", name)
			}
		}
		if len(ms) != 0 {
			t.Errorf("%s: want the unparseable candidate skipped, got %q", name, descriptions(ms))
		}
	}
	// A parseable candidate next to a skipped one is still emitted.
	ms := mutate(t, acme, "a = [\"acme:a\" /* x */, \"acme:b\"]\n")
	assertParse(t, ms)
	if len(ms) != 1 || ms[0].Description != "remove tag acme:b" || ms[0].MutatedText != "a = [\"acme:a\" /* x */, ]\n" {
		t.Errorf("got %+v", ms)
	}
}
