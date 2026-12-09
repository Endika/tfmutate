# tfmutate

Mutation testing for Terraform modules.

`tfmutate` applies small changes (mutants) to the `.tf` files of a module, for
example removing a `validation` block or turning `>=` into `<`, and runs
`terraform test` against each one. A mutant that makes the test suite fail is
**killed**; one that leaves it green is a **survivor** and points at a
behaviour your tests do not check.

It needs `terraform` (1.6 or later; CI runs 1.15) on the `PATH`, and
`git` only when you use `--since`. It makes no network calls of its own.

## Install

With Go:

```sh
go install github.com/Endika/tfmutate/cmd/tfmutate@latest
```

Supported platforms are Linux and macOS (amd64 and arm64); on Windows use WSL.
Or download the archive for your platform (linux or darwin, on amd64 or arm64) from the GitHub releases page, verify it against `checksums.txt`,
and put the `tfmutate` binary on your `PATH`.

## Quick start

```sh
go install github.com/Endika/tfmutate/cmd/tfmutate@latest
tfmutate path/to/module
tfmutate --version
```

The module directory must contain a `tests/` directory with `terraform test`
files. From a clone of this repository, try the bundled example, which needs no
providers:

```sh
tfmutate examples/basic
# basic: 8/10 mutants killed, 2 declared equivalent
```

## Operator groups

Operators come in groups, selected with `--operators` (or the `operators`
setting). The default is `core`.

| Group      | Mutations |
|------------|-----------|
| `core`     | `validation` and `precondition` blocks: removal, and changes to comparison, logical and `contains` operators in conditions |
| `security` | flips of security-related boolean attributes, removal of KMS keys, `sse_algorithm` swap |
| `tags`     | tag-map elements and prefixed tag keys; the prefixes are detected from the module or set with `tag_prefixes` |
| `contract` | removal of `postcondition`, `check` and `assert` blocks; `nullable` flip |

`--operators all` selects every group; otherwise give a comma-separated list,
for example `--operators core,tags`.

### INVALID mutants

A mutant that makes the module fail `terraform validate` is reported as
`INVALID`. It counts as neither killed nor survived. Detecting this needs the
module to validate standalone; if it does not, detection is switched off and a
warning is printed.

### Declared equivalent mutants

Some mutants change the text but not the behaviour, so no test can kill them.
Declare them in a text file, one per line, with the reason after `  # `:

```
# module | file | mutant | source line  # reason
basic | main.tf | > -> >= | condition     = length(var.name) > 0  # length is never negative
```

The `module` field is the module directory's base name, `mutant` is the
description shown in the report, and `source line` is the original line
(whitespace as in the file). Blank lines and lines starting with `#` are
ignored. Declared equivalents are counted in the header and left out of the
survivor list. The file is chosen with `--equivalents` or the `equivalents`
setting; a path that does not exist is an error.

## Usage

```
tfmutate [flags] module
```

Flags may come before or after the module.

| Flag | Meaning |
|------|---------|
| `--since REF` | only mutate `.tf` lines changed since this git ref (empty means all lines) |
| `--files LIST` | only mutate these files: comma-separated names relative to the module (for example `main.tf,variables.tf`); applied after `--since`. An unknown name is an error that names the file and the module |
| `-j`, `--jobs N` | mutants evaluated in parallel (default 1) |
| `--matrix` | report duplicate and subsumed tests; every test is isolated, so it is slower |
| `-q`, `--quiet` | do not print progress per mutant, nor the `using config` and tag prefix notices |
| `--equivalents PATH` | declared equivalent mutants (default: the `equivalents` setting, none if neither is given; `""` forces none) |
| `--timeout DUR` | limit per `terraform test` run, `0` for none (default: the `timeout` setting, else `10m`) |
| `--operators LIST` | operator groups: `core`, `security`, `tags`, `contract`, or `all` (default: the `operators` setting, else `core`) |
| `--cache DIR` | verdict cache directory (default: the user cache directory + `/tfmutate`) |
| `--no-cache` | do not read or write the verdict cache (cannot be combined with `--cache`) |
| `--list` | print the mutants as JSON lines and exit; runs no terraform and needs no `tests/` directory |
| `--version` | print the version (`dev` for a source build) and exit 0 |
| `-h`, `--help` | print the usage text and exit 0 |

### Configuration file

`.tfmutate.hcl` is searched in the module directory and then in each parent;
the nearest file wins and files are not merged. Every field is optional, and an
explicit flag wins over the file.

```hcl
operators                 = ["core"]                  # groups: core, security, tags, contract, all
tag_prefixes              = ["org:"]                  # omitted: detected; []: no prefix rule
equivalents               = "equivalents.txt"         # relative to the file itself
timeout                   = "10m"                     # Go duration
security_attributes_extra = ["my_flag"]               # extra boolean attributes to flip
```

An unknown field, a value of the wrong type or an invalid timeout is an error
that names the file and line. An explicit empty `operators = []` is an error,
like `--operators ""`. Unless `-q` is given, `tfmutate: using config <path>` is
printed to stderr once per process; a script that runs `tfmutate` once per
module therefore prints it once per module.

### Scoping: `--since` and `--files`

`--since REF` keeps only mutants on lines changed since `REF` in git (useful
in a merge request), and `--files` keeps only mutants in the named files.
Together, both apply. When nothing is left the output is
`module: nothing to mutate`, with ` (changes since REF)` appended when scoped.

### Verdict cache

Verdicts are cached on disk, keyed by the terraform version, the mutation mode,
the mutant, and a hash of the module directory (tests, lock file and
`*.tf.json` included; `.terraform/` and state files excluded, line endings
normalised) plus every local module it calls through a `./` or `../` source,
wherever it lives, including outside the repository. Registry and git sources
are covered by their source string only. Timed-out runs are never cached. Use
`--no-cache` to bypass the cache, or `--cache DIR` to choose its location.
`.terraform.lock.hcl` is part of the hash, so commit it or provider updates are
not detected.

A module whose local source lies outside the module directory is fingerprinted
but does not run in the mutation workspace, which copies only the module
directory.

### Fail-fast

Before evaluating mutants, `tfmutate` runs the unmutated suite once. If it
fails or times out, the run stops with exit code 2 and no mutant is evaluated.
An error while running any mutant also stops the whole run.

### Interruption

On SIGINT, SIGTERM or SIGHUP, `tfmutate` terminates the `terraform` processes,
removes its scratch directory and exits with `128 + signal number`.

## Output

Standard output carries a header line and then one detail line per finding.

```
<module>: <killed>/<total> mutants killed[ (changes since <ref>)], <n> declared equivalent[, <n> invalid][, <n> timed out][, <n> cached]
  SURVIVED    <file>:<line>  <description>
  INVALID     <file>:<line>  <description>
  TIMEOUT     <file>:<line>  <description>
```

- The `invalid`, `timed out` and `cached` counts appear only when non-zero,
  always in that order.
- Detail lines come in this order: all `SURVIVED`, then all `INVALID`, then all
  `TIMEOUT`. Within each kind, lines are sorted by file and then by line.
- With `--matrix`, a section follows:

  ```
  Test x mutant matrix (candidates for review):
    DUPLICATE   test_a = test_b
    SUBSUMED    test_a  <  test_b
    NO KILLS    test_c
  ```

  or `  none` when there are no findings.
- Unless `-q` is given, stderr shows one progress line per mutant
  (`[done/total] killed|SURVIVED|INVALID|TIMEOUT <file>:<line>  <description>`,
  with `(cached)` for cache hits), the `using config` notice, and the detected
  tag prefixes. Warnings always go to stderr as `tfmutate: warning: ...`.

### `--list`

`--list` prints one JSON object per mutant, compact and with no escaping of
non-ASCII characters, and exits without running terraform:

```json
{"file":"main.tf","line":10,"description":">= -> <","source_line":"condition = length(var.name) >= 3","mutated_sha256":"..."}
```

The fields are always in this order: `file`, `line`, `description`,
`source_line`, `mutated_sha256` (SHA-256 of the whole mutated file).

## Exit codes

| Code | Meaning |
|------|---------|
| `0` | no survivor: every mutant was killed, invalid, timed out or declared equivalent (also `--list` and `--help`) |
| `1` | at least one mutant survived |
| `2` | usage or configuration error, module not a directory or without `tests/`, the unmutated suite fails or times out, or an error while running |
| `128+N` | interrupted by signal `N` (for example `130` for Ctrl-C) |

`INVALID` and `TIMEOUT` mutants do not affect the exit code: a timed-out mutant
counts as killed in the `killed/total` figure and is also listed as `TIMEOUT`.

## Example

`examples/basic` is a small module that uses only the built-in
`terraform_data` resource, so it runs offline. Its `tests/basic.tftest.hcl`
kills every mutant except two on a deliberately redundant validation, which
`examples/equivalents.txt` declares as equivalent. `examples/.tfmutate.hcl`
points at that file. Without it (`--equivalents ""`) the same run exits 1 and
lists both survivors.

## Development

```sh
make build      # bin/tfmutate
make lint       # gofmt, go vet, golangci-lint
make test       # go test -race ./...
make mutation   # gremlins, with the extra mutators
```

The CI mutation job is report-only: it never fails on survivors. The bar is no
unexplained survivors, judged by a person reading the report, not a score.

The end-to-end test builds the tool and runs it on `examples/basic` with your
local `terraform`; it is skipped when `terraform` is not installed.

## License

MIT, see [LICENSE](LICENSE).
