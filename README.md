# tfmutate

Mutation testing for Terraform modules.

`tfmutate` makes small changes (mutants) to a module's `.tf` files, such as
removing a `validation` block or turning `>=` into `<`, and runs
`terraform test` against each one. If the tests fail, the mutant is **killed**.
If they still pass, it **survived**: your tests never check that behaviour.

## Quick start

You need `terraform` 1.6 or later on the `PATH`, and a module with a `tests/`
directory of `terraform test` files.

```sh
go install github.com/Endika/tfmutate/cmd/tfmutate@latest
tfmutate path/to/module
```

```
mymodule: 7/9 mutants killed
  SURVIVED    main.tf:10  >= -> <
  SURVIVED    variables.tf:30  remove validation
```

No Go? Download [`install.sh`](install.sh) from a release tag, read it, and run
it: it fetches the binary for Linux or macOS (amd64 or arm64), verifies it
against the release's `checksums.txt` and installs it.

<!-- x-release-please-start-version -->
```sh
wget -O install.sh https://raw.githubusercontent.com/Endika/tfmutate/v1.4.1/install.sh
sh install.sh 1.4.1 "$HOME/.local/bin"
```
<!-- x-release-please-end -->

`terraform` must be on `PATH`: it is not bundled. The archives are also on the
[releases page](https://github.com/Endika/tfmutate/releases). On Windows, use
WSL.

To try it from a clone of this repository, run the bundled example. It needs
no providers:

```sh
tfmutate examples/basic
# basic: 16/19 mutants killed, 3 declared equivalent
```

## In CI

Mutate only what a merge request changes, and run several mutants at once:

```sh
tfmutate --since origin/main -j 4 path/to/module
```

It exits `1` when a mutant survives, so the job fails.

In a monorepo one line covers every module. `-r` finds the modules under the
roots, each one is resolved with its own `.tfmutate.hcl`, and they run one
after the other:

```sh
tfmutate -r --since origin/main -j 4 --report json=mutation.json modules/
```

Modules without changes since the ref cost nothing: they run no terraform at
all. The reports of the modules print in order, one blank line apart, headed by
their path relative to the working directory; `--report` covers all of them.
A module that cannot run (no `tests/`, failing baseline, bad config) is
reported on stderr and the others still run; the exit code is then `2`.
`--files` and `--list-operators` need a single module.

| Exit code | Meaning |
|-----------|---------|
| `0` | no survivors |
| `1` | at least one mutant survived (or a module's score is under its `--fail-under`) |
| `2` | usage or config error, no `tests/`, or the unmutated tests already fail (in any of the modules) |
| `128+N` | interrupted by signal `N` (`130` for Ctrl-C) |

### Gradual adoption

A module with many survivors cannot go green on day one. Set a threshold on
the mutation score, `killed / (killed + survivors)` in percent (declared
equivalent and invalid mutants count for neither), and raise it as the tests
improve:

```sh
tfmutate --fail-under 80 path/to/module
```

A module fails only when its score is below the threshold; without one, any
survivor fails it. The header then ends with the score, for example
`, score 84.2% (fail under 80%)` (the score is cut down to one decimal, never rounded up), and the JSON report gains `fail_under` next
to the `score` it always has. Put `fail_under = 80` in `.tfmutate.hcl` to give
each module its own threshold; the flag wins over the file.

Flags can also come from the environment, handy in CI templates. These are
read as `TFMUTATE_<NAME>`, the flag name in upper case with `-` as `_`:
`SINCE`, `FILES`, `JOBS`, `MATRIX`, `QUIET`, `EQUIVALENTS`, `TIMEOUT`,
`OPERATORS`, `CACHE`, `NO_CACHE`, `REPORT`, `RECURSIVE` and `FAIL_UNDER`.
`TFMUTATE_REPORT` is a comma-separated list of `FORMAT=PATH`. The order is
flag, then variable, then `.tfmutate.hcl`, then default; an empty variable
counts as unset and an invalid one is a usage error (exit `2`) naming it. Any
other `TFMUTATE_*` variable is ignored, so `TFMUTATE_VERSION` never prints the
version. In the GitLab template below they go in the job's `variables:`, for
example `TFMUTATE_FAIL_UNDER: "80"`; the GitHub action has a `fail-under`
input.

### CI reports

`--report FORMAT=PATH` also writes a machine-readable report for every module
that completed, even when another one fails (exit `2`). Repeat it for several formats; `-` as the path
prints to stdout after the text report. The text report and the exit codes do
not change.

| Format | Content |
|--------|---------|
| `json` | `passed` and a `modules` list; each module has its name, path, scope, counts, every mutant with its status, and with `--matrix` the test findings |
| `junit` | JUnit XML, a `<testsuites>` root with one suite per module, named by its path: survivors are failures, equivalent, invalid and timed-out mutants are skipped |
| `gitlab` | GitLab Code Quality: survivors are `major`, timeouts `minor` |
| `sarif` | SARIF 2.1.0 for GitHub code scanning: survivors are errors, timeouts warnings |
| `github` | GitHub Actions annotations (`::error file=...,line=...::`) |
| `markdown` | short summary to append to `$GITHUB_STEP_SUMMARY` or post on a merge request; each heading names the module by its path and, with a threshold, its verdict |

Paths in the reports are relative to the working directory, so run
`tfmutate` from the repository root. In `json`, `killed` does not include the
timed-out mutants, which have their own count and the status `timeout`.

GitHub Actions: the packaged action installs a verified binary, annotates
survivors on the pull request and writes the job summary. It needs the history
(`fetch-depth: 0`) and Terraform on the runner, so run `actions/checkout` and
`hashicorp/setup-terraform` first. On pull requests it mutates only the lines
changed against the base branch.

```yaml
permissions:
  contents: read
  security-events: write # upload-sarif
steps:
  - uses: actions/checkout@v7
    with:
      fetch-depth: 0
  - uses: hashicorp/setup-terraform@v4
    with:
      terraform_wrapper: false
  - id: tfmutate
    uses: Endika/tfmutate@v1
    with:
      modules: modules/network modules/db
      jobs: 4
      sarif: tfmutate.sarif
  - uses: github/codeql-action/upload-sarif@v4
    if: ${{ !cancelled() }}
    with:
      sarif_file: tfmutate.sarif
```

| Input | Default | Meaning |
|-------|---------|---------|
| `modules` | `.` | modules, separated by whitespace |
| `recursive` | `false` | find modules below those directories (`-r`) |
| `since` | pull request base | git ref; empty on other events means every line |
| `jobs` | `1` | mutants run at once; empty leaves it to `TFMUTATE_JOBS` |
| `args` | | extra flags, e.g. `--no-cache --operators security` |
| `fail-under` | | minimum mutation score in percent instead of failing on any survivor |
| `version` | the action's own | tfmutate version to install; empty uses the `tfmutate` on `PATH` |
| `annotations` | `true` | GitHub annotations for survivors |
| `step-summary` | `true` | markdown summary in the job summary |
| `sarif` | | path to write a SARIF report |
| `json` | `$RUNNER_TEMP/tfmutate.json` | path of the JSON report |

<!-- x-release-please-start-version -->
Outputs: `exit-code`, `json` and `sarif`. The step fails with tfmutate's exit
code. Pin a release (`@v1.4.1`) or a commit instead of `@v1` if you want
updates to be explicit.
<!-- x-release-please-end -->

GitLab CI: include the template from a tag and extend its hidden job. It runs
in the `hashicorp/terraform` image, mutates only the merge request's changes
and publishes the JUnit and Code Quality reports.

```yaml
include:
  - remote: https://raw.githubusercontent.com/Endika/tfmutate/v1/ci/gitlab/tfmutate.yml

mutation:
  extends: .tfmutate
  variables:
    TFMUTATE_MODULES: modules/network modules/db
    TFMUTATE_JOBS: "4"
```

`TERRAFORM_VERSION`, `TFMUTATE_VERSION`, `TFMUTATE_MODULES`, `TFMUTATE_ARGS`
and `TFMUTATE_JOBS` are the variables. `TFMUTATE_MODULES` and `TFMUTATE_ARGS`
are split on whitespace.

## What it mutates

Operators come in groups. Pick groups with `--operators` (default `core`;
`all` for every group):

| Group | Mutations |
|-------|-----------|
| `core` (default) | `validation` and `precondition` blocks removed; comparison, logical, `contains`, `startswith`/`endswith` and `anytrue`/`alltrue` operators changed; numbers in comparisons shifted by one; elements dropped from `contains([...], x)`; regex bounds, anchors and `+` loosened |
| `security` | security-related booleans flipped, KMS keys removed, `sse_algorithm` swapped; opt-in: more booleans, AWS policy and protocol values, CIDR blocks opened |
| `tags` | tag-map entries and prefixed tag keys removed |
| `contract` | `postcondition`, `check` and `assert` blocks removed; `nullable` flipped; opt-in: variable defaults flipped, `optional()` defaults removed, types loosened |
| `logic` | ternary results swapped, comparison and boolean operators swapped outside conditions, `depends_on` removed; opt-in: `ignore_changes` elements dropped |
| `all` | every group above |

Selecting a group turns on its default operators (**D** in the table below).
The opt-in ones (**O**) only run when you enable them in the
[config file](#config-file).

### Operator catalog

Every mutation belongs to a named operator. `tfmutate --list-operators` prints
this catalog for the current configuration.

| Operator | Group | D/O | What it does | Configurable lists (defaults) |
|----------|-------|-----|--------------|-------------------------------|
| `remove_validation` | core | D | removes `validation` and `precondition` blocks | `blocks` (`validation`, `precondition`) |
| `compare_swap` | core | D | `==` and `!=` swapped; `<=` to `>`, `>=` to `<`, `>` to `>=`, `<` to `<=` | |
| `boolean_swap` | core | D | `&&` and `\|\|` swapped | |
| `quantifier_swap` | core | D | `alltrue` and `anytrue` swapped | |
| `negate_call` | core | D | `fn(` to `!fn(` for `contains`, `can`, `startswith`, `endswith` | `functions` (`contains`, `can`, `startswith`, `endswith`) |
| `remove_negation` | core | D | removes the `!` of `!fn(`, `!var.x`, `!local.x` and `!(` | |
| `regex_bound_shift` | core | D | regex `{n,m}` bounds changed by one | |
| `number_shift` | core | D | the number a comparison uses, plus and minus one (never below 0) | |
| `contains_element_removal` | core | D | drops one element of the literal list in `contains([...], x)` | |
| `regex_anchor` | core | D | removes a regex `^` or `$`; `+` to `*` | |
| `affix_swap` | core | D | `startswith` and `endswith` swapped | |
| `flip_bool` | security | D | flips a literal boolean | `attributes` (13: `encrypted`, `storage_encrypted`, `enable_key_rotation`, `bucket_key_enabled`, `deletion_protection`, `prevent_destroy`, `block_public_acls`, `block_public_policy`, `ignore_public_acls`, `restrict_public_buckets`, `force_destroy`, `publicly_accessible`, `sensitive`) |
| `flip_bool_extended` | security | O | flips more literal booleans | `attributes` (`skip_final_snapshot`, `multi_az`, `map_public_ip_on_launch`, `associate_public_ip_address`, `enable_dns_support`, `enable_dns_hostnames`, `enabled`) |
| `remove_kms` | security | D | removes a KMS key attribute | `attributes` (`kms_key_id`, `kms_key_arn`, `kms_master_key_id`, `kms_key`) |
| `value_swap` | security | D | replaces a literal value of an attribute | `swaps` (`sse_algorithm`: `aws:kms` and `aws:kms:dsse` to `AES256`) |
| `aws_value_swap` | security | O | replaces AWS policy and protocol values by weaker ones | `swaps` (`effect`/`Effect` `Deny` to `Allow`; `http_tokens` `required` to `optional`; `viewer_protocol_policy` `redirect-to-https`/`https-only` to `allow-all`; `protocol` `HTTPS` to `HTTP`; `status` `Enabled` to `Disabled`) |
| `open_cidr` | security | O | replaces one prefix of a CIDR list by `0.0.0.0/0` (`::/0` for IPv6); nothing if the list is already open | `attributes` (`cidr_blocks`, `ipv6_cidr_blocks`, `cidr_ipv4`, `cidr_ipv6`, `public_access_cidrs`) |
| `tag_removal` | tags | D | removes tag-map entries and prefixed tag keys (prefixes: `tag_prefixes`) | |
| `remove_postcondition` | contract | D | removes `postcondition` blocks | |
| `remove_check` | contract | D | removes top-level `check` blocks | |
| `remove_assert` | contract | D | removes `assert` blocks | |
| `flip_nullable` | contract | D | flips `nullable` | |
| `flip_variable_default` | contract | O | flips the boolean `default` of a `variable` | |
| `remove_optional_default` | contract | O | `optional(T, d)` to `optional(T)` | |
| `loosen_type` | contract | O | the `type` of a `variable` to `any` | |
| `ternary_swap` | logic | D | `c ? a : b` to `c ? b : a` | |
| `expression_operator_swap` | logic | D | `compare_swap` and `boolean_swap` outside `condition` | |
| `remove_depends_on` | logic | D | removes `depends_on` of `data` and `module` blocks | |
| `ignore_changes_removal` | logic | O | drops one element of `lifecycle { ignore_changes = [...] }` | |

`swaps` is a list of `{ attribute, from, to }` objects. A swap matches the HCL
attribute and also the literal key of an object (as in
`jsonencode({ Effect = "Deny" })`), except inside `variable` blocks and the
`tags`/`tags_all` attributes.

#### Notes on opt-in and noisy operators

- **contract.** `flip_variable_default` survives when no `run` leaves the
  variable at its default, which is normal when the test has a global
  `variables` block. `remove_optional_default` is killed when the module reads
  the attribute without `coalesce` or `try`. `loosen_type` mostly gives
  equivalent mutants: type errors are not caught by `expect_failures`, and on
  primitives the behaviour rarely changes. Turn it on to audit `object` types
  with `optional(...)` or collections with implicit conversions, not as a
  metric.
- **security.** `enabled` in `flip_bool_extended` is generic and noisy.
  `status` in `aws_value_swap` becomes `Disabled` (not `Suspended`, which
  breaks lifecycle rules).
- **logic.** `ternary_swap` on `count` or `for_each` needs a `run` whose
  condition takes each value. It skips ternaries whose condition is `==`, `!=`,
  `<=` or `>=` (the operator swap covers them) and `!x` inside `condition`.
  `remove_depends_on` only touches `data` and `module` blocks: on a resource
  it is always equivalent. `ignore_changes_removal` is opt-in because only an
  `apply` followed by another `run` that changes the attribute kills it.

A mutant that breaks `terraform validate` is reported as `INVALID` and counts
as neither killed nor survived.

### Equivalent mutants

Some mutants change the text but not the behaviour, so no test can kill them.
List them in a file, one per line, with the reason after `  # `:

```
# module | file | mutant | source line  # reason
basic | main.tf | > -> >= | condition     = length(var.name) > 0  # length is never negative
```

Separate the fields with ` | ` (a space on each side). A mutant description
never holds a `|` other than `||` (a single `|` of the code is shown as `/`),
so `|| -> &&` can be declared too. Two mutants on the same line with the same
description are told apart by a suffix: `&& -> || #2`.

Pass it with `--equivalents FILE`. Declared equivalents are counted but not
listed as survivors.

## Options

```
tfmutate [flags] module [module...]
```

| Flag | Meaning |
|------|---------|
| `-r`, `--recursive` | each argument is a root: every directory under it (itself included) with a `tests/` holding a `*.tftest.hcl` is a module; hidden directories are skipped; none found is an error |
| `--since REF` | only mutate lines changed since this git ref |
| `--files LIST` | only mutate these files, comma-separated (`main.tf,variables.tf`) |
| `-j`, `--jobs N` | mutants run in parallel (default 1) |
| `--operators LIST` | operator groups (default `core`) |
| `--list-operators` | print the operator catalog and whether each is active, without running terraform |
| `--equivalents FILE` | declared equivalent mutants |
| `--timeout DUR` | limit per `terraform test` run (default `10m`, `0` for none) |
| `--fail-under PCT` | pass while the mutation score is at least `PCT` (0 to 100) instead of failing on any survivor; see [Gradual adoption](#gradual-adoption) |
| `--matrix` | also report duplicate, subsumed and never-killing tests (slower) |
| `--report FORMAT=PATH` | also write a `json`, `junit`, `gitlab`, `sarif`, `github` or `markdown` report; repeatable, `-` is stdout |
| `--list` | print the mutants as JSON lines, each with its `module`, without running terraform |
| `--no-cache`, `--cache DIR` | skip the verdict cache, or move it |
| `-q`, `--quiet` | no progress lines |
| `--version`, `-h` | version, help |

### Config file

Instead of flags, put a `.tfmutate.hcl` in the module or any parent directory.
The nearest one wins, and flags override it. Every field is optional:

```hcl
operators    = ["core", "tags"]
tag_prefixes = ["org:"]           # omitted: detected from the module
equivalents  = "equivalents.txt"  # relative to this file
timeout      = "10m"
fail_under   = 80                 # minimum mutation score in percent
```

#### Operator blocks

An `operator "<name>"` block configures one operator of the catalog.
All its attributes are optional:

- `enabled`: `true` or `false`.
- `<list>`: replaces the default list of the operator.
- `<list>_extra`: adds to the list (the default one, or the one `<list>` sets), without duplicates.

```hcl
# Turn off a default operator.
operator "remove_negation" {
  enabled = false
}

# Turn on an opt-in operator, even if its group is not selected.
operator "open_cidr" {
  enabled = true
}

# Replace a list: only these functions are negated. An empty list means no mutants.
operator "negate_call" {
  functions = ["contains"]
}

# Extend a list (runs when the security group is selected).
operator "flip_bool" {
  attributes_extra = ["my_flag"]
}

# Swaps are { attribute, from, to } objects (runs when the security group is selected).
operator "value_swap" {
  swaps_extra = [
    { attribute = "sse_algorithm", from = "aws:kms", to = "aws:kms:dsse" },
  ]
}
```

An operator runs when:

1. its block says `enabled = true`, even if its group is not selected; or
2. its group is selected, it is a default (**D**) operator, and its block does not say `enabled = false`.

`enabled = false` turns it off always. The order of the blocks in the file does
not matter: operators run in catalog order.

The values must be literals (strings, numbers, booleans, lists and objects of
them): expressions, variables and function calls are rejected. The file is
limited to 1 MiB. An unknown operator, an unknown attribute, a list the
operator does not have, a malformed `swaps` or a duplicated block is a config
error (exit `2`) that names the file and line and lists the valid names.

#### Listing operators

```sh
tfmutate --list-operators examples/basic
```

```
remove_validation core D active
...
flip_bool security D inactive
flip_bool_extended security O inactive
...
ignore_changes_removal logic O inactive
```

Each line has the operator, its group, **D** (default in its group) or **O**
(opt-in), and whether it is `active` with the current groups and operator
blocks.

### Good to know

- **Cache.** Results are cached per module contents and terraform version, so
  re-running an unchanged module skips the mutants it already ran. Commit
  `.terraform.lock.hcl`, or provider updates go unnoticed.
- **Failing tests first.** If the unmutated tests fail, nothing is mutated and
  the exit code is `2`.
- **Local modules.** Modules called through `./` or `../` count for the cache
  and are copied into the workspace with their layout relative to the module.
  The `source` of `run` blocks in tests and paths read with `file("../x")` are
  not followed.
- **Stopping terraform.** When a mutant is detected early or a run times out,
  tfmutate stops terraform as Ctrl-C does, so `terraform test` still destroys
  what `apply` runs created; it waits up to 2 minutes before killing it.

## Development

```sh
make build      # bin/tfmutate
make lint       # gofmt, go vet, golangci-lint
make test       # go test -race ./...
make mutation   # gremlins; fails on any surviving or uncovered mutant
```

`make mutation BASE=origin/main` mutates only the lines changed since that
ref, as CI does. It ends with the list of mutants to fix (file, line, column,
mutator); on GitHub Actions they are also annotations on the diff. The
end-to-end test runs `examples/basic` and is skipped when `terraform` is not
installed.

## License

MIT, see [LICENSE](LICENSE).
