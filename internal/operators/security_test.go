package operators_test

import (
	"testing"

	hclv2 "github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"

	"github.com/Endika/tfmutate/internal/domain"
	"github.com/Endika/tfmutate/internal/operators"
)

func assertParse(t *testing.T, ms []domain.Mutant) {
	t.Helper()
	for _, m := range ms {
		if _, d := hclsyntax.ParseConfig([]byte(m.MutatedText), "m.tf", hclv2.InitialPos); d.HasErrors() {
			t.Errorf("%s does not parse: %v\n%s", m.Description, d, m.MutatedText)
		}
	}
}

type want struct {
	desc, text, source string
	line               int
}

func check(t *testing.T, op domain.Operator, src string, wants []want) {
	t.Helper()
	ms := mutate(t, op, src)
	assertParse(t, ms)
	if len(ms) != len(wants) {
		t.Fatalf("got %d mutants %v, want %d", len(ms), descriptions(ms), len(wants))
	}
	for i, w := range wants {
		m := ms[i]
		if m.Description != w.desc || m.MutatedText != w.text || m.SourceLine != w.source || m.Line != w.line || m.File != "main.tf" {
			t.Errorf("mutant %d:\n got %+v\nwant %+v", i, m, w)
		}
	}
}

func TestSecurityFlip(t *testing.T) {
	flip := operators.SecurityFlip{Attrs: []string{"encrypted", "force_destroy", "sensitive"}}
	t.Run("both directions, sorted by offset", func(t *testing.T) {
		src := "resource \"x\" \"y\" {\n  force_destroy = false\n  nested {\n    encrypted = true\n  }\n}\n"
		check(t, flip, src, []want{
			{"flip force_destroy", "resource \"x\" \"y\" {\n  force_destroy = true\n  nested {\n    encrypted = true\n  }\n}\n", "force_destroy = false", 2},
			{"flip encrypted", "resource \"x\" \"y\" {\n  force_destroy = false\n  nested {\n    encrypted = false\n  }\n}\n", "encrypted = true", 4},
		})
	})
	t.Run("sensitive in an output", func(t *testing.T) {
		src := "output \"o\" {\n  value     = 1\n  sensitive = true\n}\n"
		check(t, flip, src, []want{{"flip sensitive", "output \"o\" {\n  value     = 1\n  sensitive = false\n}\n", "sensitive = true", 3}})
	})
	t.Run("non literals and unlisted names are left alone", func(t *testing.T) {
		src := "r \"a\" \"b\" {\n  encrypted     = var.encrypted\n  force_destroy = !true\n  sensitive     = \"true\"\n  other         = true\n}\n"
		check(t, flip, src, nil)
	})
	t.Run("a non literal does not stop later flips", func(t *testing.T) {
		src := "r \"a\" \"b\" {\n  encrypted     = var.encrypted\n  force_destroy = true\n}\n"
		check(t, flip, src, []want{{"flip force_destroy", "r \"a\" \"b\" {\n  encrypted     = var.encrypted\n  force_destroy = false\n}\n", "force_destroy = true", 3}})
	})
}

func TestAttributeRemoval(t *testing.T) {
	rm := operators.AttributeRemoval{Attrs: []string{"kms_master_key_id", "kms_key_id"}}
	t.Run("nested block, whole line", func(t *testing.T) {
		src := "resource \"x\" \"y\" {\n  rule {\n    apply {\n      kms_master_key_id = aws_kms_key.k.arn\n      sse_algorithm     = \"aws:kms\"\n    }\n  }\n}\n"
		check(t, rm, src, []want{{"remove kms_master_key_id",
			"resource \"x\" \"y\" {\n  rule {\n    apply {\n      sse_algorithm     = \"aws:kms\"\n    }\n  }\n}\n",
			"kms_master_key_id = aws_kms_key.k.arn", 4}})
	})
	t.Run("multi-line value", func(t *testing.T) {
		src := "a {\n  kms_key_id = join(\n    \"\",\n    [\"x\"],\n  )\n  b = 1\n}\n"
		check(t, rm, src, []want{{"remove kms_key_id", "a {\n  b = 1\n}\n", "kms_key_id = join(", 2}})
	})
	t.Run("last line without newline", func(t *testing.T) {
		check(t, rm, "a = 1\nkms_key_id = 2", []want{{"remove kms_key_id", "a = 1\n", "kms_key_id = 2", 2}})
	})
	t.Run("single-line block removes just the attribute", func(t *testing.T) {
		src := "a {\n  b { kms_key_id = x }\n}\n"
		check(t, rm, src, []want{{"remove kms_key_id", "a {\n  b {  }\n}\n", "b { kms_key_id = x }", 2}})
	})
	t.Run("trailing comment goes with the line", func(t *testing.T) {
		src := "a {\n  kms_key_id = x # why\n}\n"
		check(t, rm, src, []want{{"remove kms_key_id", "a {\n}\n", "kms_key_id = x # why", 2}})
	})
}

func TestValueSwap(t *testing.T) {
	kms := operators.ValueSwap{Swaps: []operators.Swap{{Attr: "sse_algorithm", From: "aws:kms", To: "AES256"}}}
	t.Run("swaps the literal", func(t *testing.T) {
		check(t, kms, "a {\n  sse_algorithm = \"aws:kms\"\n}\n", []want{{"sse_algorithm aws:kms -> AES256", "a {\n  sse_algorithm = \"AES256\"\n}\n", "sse_algorithm = \"aws:kms\"", 2}})
	})
	t.Run("a non-matching value does not hide a later match", func(t *testing.T) {
		src := "a { sse_algorithm = var.alg }\nb { sse_algorithm = \"x${var.y}\" }\nc { sse_algorithm = \"AES256\" }\nd { sse_algorithm = \"aws:kms\" }\n"
		check(t, kms, src, []want{{"sse_algorithm aws:kms -> AES256", "a { sse_algorithm = var.alg }\nb { sse_algorithm = \"x${var.y}\" }\nc { sse_algorithm = \"AES256\" }\nd { sse_algorithm = \"AES256\" }\n", "d { sse_algorithm = \"aws:kms\" }", 4}})
	})
	t.Run("AES256, other values, interpolations and other names are not mutated", func(t *testing.T) {
		src := "a { sse_algorithm = \"AES256\" }\nb { sse_algorithm = \"aws:kms:dsse\" }\nc { sse_algorithm = \"aws:kms${var.x}\" }\nd { sse_algorithm = var.alg }\ne { other = \"aws:kms\" }\n"
		check(t, kms, src, nil)
	})
}

func TestSecurityGroupOrderAndExtra(t *testing.T) {
	ops, err := operators.Resolve([]operators.Group{operators.GroupSecurity},
		map[string]operators.Override{"flip_bool": {Extra: map[string][]string{"attributes": {"my_flag", "encrypted"}}}},
		operators.Options{})
	if err != nil {
		t.Fatal(err)
	}
	src := "r \"a\" \"b\" {\n  my_flag = true\n  encrypted = false\n  kms_key_arn = x\n  sse_algorithm = \"aws:kms:dsse\"\n}\n"
	ms, err := operators.GenerateMutants(map[string][]byte{"main.tf": []byte(src)}, ops)
	if err != nil {
		t.Fatal(err)
	}
	assertParse(t, ms)
	got := descriptions(ms)
	want := []string{"flip my_flag", "flip encrypted", "remove kms_key_arn", "sse_algorithm aws:kms:dsse -> AES256"}
	if !eq(got, want) {
		t.Fatalf("got %q, want %q", got, want)
	}
	if ms[3].MutatedText != "r \"a\" \"b\" {\n  my_flag = true\n  encrypted = false\n  kms_key_arn = x\n  sse_algorithm = \"AES256\"\n}\n" {
		t.Errorf("%q", ms[3].MutatedText)
	}
}

func TestSecurityOperatorsReportParseErrors(t *testing.T) {
	for _, op := range operators.ForGroups([]operators.Group{operators.GroupSecurity}, operators.Options{}) {
		if _, err := op.Mutate("bad.tf", []byte("x {")); err == nil {
			t.Errorf("%T: want an error for invalid HCL", op)
		}
	}
}

func TestValueSwapObjectKeys(t *testing.T) {
	swap := operators.ValueSwap{Swaps: []operators.Swap{{Attr: "Effect", From: "Deny", To: "Allow"}}}
	t.Run("jsonencode object, quoted key and nesting", func(t *testing.T) {
		src := "r \"a\" \"b\" {\n  policy = jsonencode({\n    Statement = [{\n      Effect = \"Deny\"\n      \"Effect\" = \"Deny\"\n      Other = \"Deny\"\n    }]\n  })\n}\n"
		check(t, swap, src, []want{
			{"Effect Deny -> Allow", "r \"a\" \"b\" {\n  policy = jsonencode({\n    Statement = [{\n      Effect = \"Allow\"\n      \"Effect\" = \"Deny\"\n      Other = \"Deny\"\n    }]\n  })\n}\n", "Effect = \"Deny\"", 4},
			{"Effect Deny -> Allow", "r \"a\" \"b\" {\n  policy = jsonencode({\n    Statement = [{\n      Effect = \"Deny\"\n      \"Effect\" = \"Allow\"\n      Other = \"Deny\"\n    }]\n  })\n}\n", "\"Effect\" = \"Deny\"", 5},
		})
	})
	t.Run("other values and computed keys are left alone", func(t *testing.T) {
		src := "a = { Effect = \"Allow\", (var.k) = \"Deny\", Effect2 = \"Deny\" }\nb = { Effect = var.e }\n"
		check(t, swap, src, nil)
	})
	t.Run("an attribute with the same name still swaps", func(t *testing.T) {
		src := "a {\n  Effect = \"Deny\"\n}\n"
		check(t, swap, src, []want{{"Effect Deny -> Allow", "a {\n  Effect = \"Allow\"\n}\n", "Effect = \"Deny\"", 2}})
	})
}

func TestValueSwapSkipsVariablesAndTags(t *testing.T) {
	swap := operators.ValueSwap{Swaps: []operators.Swap{
		{Attr: "sse_algorithm", From: "aws:kms", To: "AES256"},
		{Attr: "status", From: "Enabled", To: "Disabled"},
	}}
	src := "variable \"v\" {\n  default = { sse_algorithm = \"aws:kms\" }\n  validation {\n    condition = true\n  }\n}\n" +
		"resource \"r\" \"x\" {\n  tags     = { status = \"Enabled\" }\n  tags_all = { status = \"Enabled\" }\n}\n" +
		"module \"m\" {\n  rules = { status = \"Enabled\" }\n  sse_algorithm = \"aws:kms\"\n}\n"
	ms := mutate(t, swap, src)
	assertParse(t, ms)
	if got := descriptions(ms); !eq(got, []string{"sse_algorithm aws:kms -> AES256", "status Enabled -> Disabled"}) {
		t.Fatalf("got %q", got)
	}
	if ms[0].Line != 13 || ms[1].Line != 12 {
		t.Errorf("lines %d, %d", ms[0].Line, ms[1].Line)
	}
}

func TestOpenCIDR(t *testing.T) {
	op := operators.OpenCIDR{Attrs: []string{"cidr_blocks", "ipv6_cidr_blocks"}}
	op2 := operators.OpenCIDR{Attrs: []string{"cidr_blocks", "ipv6_cidr_blocks", "public_access_cidrs"}}
	t.Run("tuple elements and string values", func(t *testing.T) {
		src := "resource \"aws_security_group\" \"s\" {\n  cidr_blocks      = [\"10.0.0.0/8\", \"192.168.1.0/24\"]\n  ipv6_cidr_blocks = [\"2001:db8::/32\"]\n}\nx {\n  cidr_blocks = \"172.16.0.0/12\"\n}\n"
		check(t, op, src, []want{
			{"cidr_blocks 10.0.0.0/8 -> 0.0.0.0/0", "resource \"aws_security_group\" \"s\" {\n  cidr_blocks      = [\"0.0.0.0/0\", \"192.168.1.0/24\"]\n  ipv6_cidr_blocks = [\"2001:db8::/32\"]\n}\nx {\n  cidr_blocks = \"172.16.0.0/12\"\n}\n", "cidr_blocks      = [\"10.0.0.0/8\", \"192.168.1.0/24\"]", 2},
			{"cidr_blocks 192.168.1.0/24 -> 0.0.0.0/0", "resource \"aws_security_group\" \"s\" {\n  cidr_blocks      = [\"10.0.0.0/8\", \"0.0.0.0/0\"]\n  ipv6_cidr_blocks = [\"2001:db8::/32\"]\n}\nx {\n  cidr_blocks = \"172.16.0.0/12\"\n}\n", "cidr_blocks      = [\"10.0.0.0/8\", \"192.168.1.0/24\"]", 2},
			{"ipv6_cidr_blocks 2001:db8::/32 -> ::/0", "resource \"aws_security_group\" \"s\" {\n  cidr_blocks      = [\"10.0.0.0/8\", \"192.168.1.0/24\"]\n  ipv6_cidr_blocks = [\"::/0\"]\n}\nx {\n  cidr_blocks = \"172.16.0.0/12\"\n}\n", "ipv6_cidr_blocks = [\"2001:db8::/32\"]", 3},
			{"cidr_blocks 172.16.0.0/12 -> 0.0.0.0/0", "resource \"aws_security_group\" \"s\" {\n  cidr_blocks      = [\"10.0.0.0/8\", \"192.168.1.0/24\"]\n  ipv6_cidr_blocks = [\"2001:db8::/32\"]\n}\nx {\n  cidr_blocks = \"0.0.0.0/0\"\n}\n", "cidr_blocks = \"172.16.0.0/12\"", 6},
		})
	})
	t.Run("an element that is skipped does not hide a later one", func(t *testing.T) {
		src := "a {\n  cidr_blocks = [var.x, \"junk\", \"10.0.0.0/8\"]\n}\n"
		check(t, op, src, []want{{"cidr_blocks 10.0.0.0/8 -> 0.0.0.0/0",
			"a {\n  cidr_blocks = [var.x, \"junk\", \"0.0.0.0/0\"]\n}\n",
			"cidr_blocks = [var.x, \"junk\", \"10.0.0.0/8\"]", 2}})
	})
	t.Run("a tuple that already holds the open prefix of a family is not mutated for it", func(t *testing.T) {
		src := "a {\n  cidr_blocks = [\"10.0.0.0/8\", \"0.0.0.0/0\"]\n  ipv6_cidr_blocks = [\"::/0\", \"2001:db8::/32\"]\n  public_access_cidrs = [\"::/0\", \"10.0.0.0/8\"]\n}\n"
		check(t, op2, src, []want{{"public_access_cidrs 10.0.0.0/8 -> 0.0.0.0/0",
			"a {\n  cidr_blocks = [\"10.0.0.0/8\", \"0.0.0.0/0\"]\n  ipv6_cidr_blocks = [\"::/0\", \"2001:db8::/32\"]\n  public_access_cidrs = [\"::/0\", \"0.0.0.0/0\"]\n}\n",
			"public_access_cidrs = [\"::/0\", \"10.0.0.0/8\"]", 4}})
	})
	t.Run("addresses without a prefix are not mutated", func(t *testing.T) {
		check(t, op, "a {\n  cidr_blocks = [\"10.0.0.1\", \"::1\"]\n}\n", nil)
	})
	t.Run("already open, interpolated, commented, invalid and unlisted are not mutated", func(t *testing.T) {
		src := "a {\n  cidr_blocks      = [\"0.0.0.0/0\", \"${var.net}/16\", var.cidr, \"not a cidr\", \"\"]\n  ipv6_cidr_blocks = [\"::/0\", \"::0/0\"]\n  # cidr_blocks = [\"10.0.0.0/8\"]\n  other = [\"10.0.0.0/8\"]\n  cidr_blocks_x = \"10.0.0.0/8\"\n}\n"
		check(t, op, src, nil)
	})
}

func TestOptInSecurityOperators(t *testing.T) {
	const src = "resource \"aws_db_instance\" \"d\" {\n  multi_az = false\n  encrypted = true\n}\n" +
		"data \"aws_iam_policy_document\" \"p\" {\n  statement {\n    effect = \"Deny\"\n  }\n}\n" +
		"resource \"aws_security_group\" \"s\" {\n  cidr_blocks = [\"10.0.0.0/8\"]\n}\n" +
		"resource \"aws_instance\" \"i\" {\n  metadata_options {\n    http_tokens = \"required\"\n  }\n}\n"
	gen := func(groups []operators.Group, ov map[string]operators.Override) []string {
		t.Helper()
		ops, err := operators.Resolve(groups, ov, operators.Options{})
		if err != nil {
			t.Fatal(err)
		}
		ms, err := operators.GenerateMutants(map[string][]byte{"main.tf": []byte(src)}, ops)
		if err != nil {
			t.Fatal(err)
		}
		assertParse(t, ms)
		return descriptions(ms)
	}
	sec := []operators.Group{operators.GroupSecurity}
	t.Run("a selected group does not turn them on", func(t *testing.T) {
		if got := gen(sec, nil); !eq(got, []string{"flip encrypted"}) {
			t.Fatalf("got %q", got)
		}
	})
	t.Run("enabled true turns each on without the group", func(t *testing.T) {
		on := map[string]operators.Override{
			"flip_bool_extended": {Enabled: ptr(true)},
			"aws_value_swap":     {Enabled: ptr(true)},
			"open_cidr":          {Enabled: ptr(true)},
		}
		want := []string{"flip multi_az", "effect Deny -> Allow", "http_tokens required -> optional", "cidr_blocks 10.0.0.0/8 -> 0.0.0.0/0"}
		if got := gen(nil, on); !eq(got, want) {
			t.Fatalf("got %q, want %q", got, want)
		}
	})
	t.Run("flip_bool_extended does not repeat a flip_bool mutant", func(t *testing.T) {
		ov := map[string]operators.Override{"flip_bool_extended": {Enabled: ptr(true),
			Extra: map[string][]string{"attributes": {"encrypted"}}}}
		got := gen(sec, ov)
		if !eq(got, []string{"flip encrypted", "flip multi_az"}) {
			t.Fatalf("got %q", got)
		}
	})
	t.Run("lists are configurable", func(t *testing.T) {
		ov := map[string]operators.Override{
			"aws_value_swap": {Enabled: ptr(true), Swaps: &[]operators.Swap{{Attr: "effect", From: "Deny", To: "Nope"}}},
			"open_cidr":      {Enabled: ptr(true), Lists: map[string][]string{"attributes": {}}},
		}
		if got := gen(nil, ov); !eq(got, []string{"effect Deny -> Nope"}) {
			t.Fatalf("got %q", got)
		}
		ov = map[string]operators.Override{
			"aws_value_swap": {Enabled: ptr(true), SwapsExtra: []operators.Swap{{Attr: "multi_az", From: "x", To: "y"}}},
		}
		if got := gen(nil, ov); !eq(got, []string{"effect Deny -> Allow", "http_tokens required -> optional"}) {
			t.Fatalf("got %q", got)
		}
		src2 := "r {\n  source_ranges = [\"10.0.0.0/8\"]\n}\n"
		ops, err := operators.Resolve(nil, map[string]operators.Override{"open_cidr": {
			Enabled: ptr(true), Extra: map[string][]string{"attributes": {"source_ranges"}}}}, operators.Options{})
		if err != nil {
			t.Fatal(err)
		}
		ms, err := operators.GenerateMutants(map[string][]byte{"main.tf": []byte(src2)}, ops)
		if err != nil || len(ms) != 1 || ms[0].Description != "source_ranges 10.0.0.0/8 -> 0.0.0.0/0" {
			t.Fatalf("%v %v", ms, err)
		}
	})
}
