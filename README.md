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

No Go? Download the binary for Linux or macOS (amd64 or arm64) from the
[releases page](https://github.com/Endika/tfmutate/releases) and check it
against `checksums.txt`. On Windows, use WSL.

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

| Exit code | Meaning |
|-----------|---------|
| `0` | no survivors |
| `1` | at least one mutant survived |
| `2` | usage or config error, no `tests/`, or the unmutated tests already fail |
| `128+N` | interrupted by signal `N` (`130` for Ctrl-C) |

## What it mutates

Pick groups with `--operators` (default `core`; `all` for every group):

| Group | Mutations |
|-------|-----------|
| `core` | `validation` and `precondition` blocks: removed, their comparison, logical, `contains`, `startswith`/`endswith` and `anytrue`/`alltrue` operators changed, numbers compared against shifted by one, elements dropped from `contains([...], x)`, regex bounds, anchors and `+` loosened |
| `security` | security-related booleans flipped, KMS keys removed, `sse_algorithm` swapped |
| `tags` | tag-map entries and prefixed tag keys removed |
| `contract` | `postcondition`, `check` and `assert` blocks removed; `nullable` flipped |
| `logic` | ternary results swapped, comparison and boolean operators swapped outside conditions, `depends_on` removed, `ignore_changes` elements dropped |

A mutant that breaks `terraform validate` is reported as `INVALID` and counts
as neither killed nor survived.

### Equivalent mutants

Some mutants change the text but not the behaviour, so no test can kill them.
List them in a file, one per line, with the reason after `  # `:

```
# module | file | mutant | source line  # reason
basic | main.tf | > -> >= | condition     = length(var.name) > 0  # length is never negative
```

Write the fields separated by ` | ` (with spaces); it is the recommended
format. Entries without spaces around the first `|`
(`basic|main.tf|> -> >=|condition = ...`) are cut at each of the first three
`|`, as in earlier versions, and cannot declare `||` mutants such as
`|| -> &&`. A mutant description never holds a `|` other than `||` (a single
`|` of the code is shown as `/`). Two mutants on the same line with the same
description are told apart by a suffix: `&& -> || #2`.

Pass it with `--equivalents FILE`. Declared equivalents are counted but not
listed as survivors.

## Options

```
tfmutate [flags] module
```

| Flag | Meaning |
|------|---------|
| `--since REF` | only mutate lines changed since this git ref |
| `--files LIST` | only mutate these files, comma-separated (`main.tf,variables.tf`) |
| `-j`, `--jobs N` | mutants run in parallel (default 1) |
| `--operators LIST` | operator groups (default `core`) |
| `--equivalents FILE` | declared equivalent mutants |
| `--timeout DUR` | limit per `terraform test` run (default `10m`, `0` for none) |
| `--matrix` | also report duplicate, subsumed and never-killing tests (slower) |
| `--list` | print the mutants as JSON lines without running terraform |
| `--no-cache`, `--cache DIR` | skip the verdict cache, or move it |
| `-q`, `--quiet` | no progress lines |
| `--version`, `-h` | version, help |

### Config file

Instead of flags, put a `.tfmutate.hcl` in the module or any parent directory.
The nearest one wins, and flags override it. Every field is optional:

```hcl
operators                 = ["core", "tags"]
tag_prefixes              = ["org:"]           # omitted: detected from the module
equivalents               = "equivalents.txt"  # relative to this file
timeout                   = "10m"
security_attributes_extra = ["my_flag"]        # more booleans to flip
```

### Good to know

- **Cache.** Results are cached per module contents and terraform version, so
  re-running an unchanged module skips the mutants it already ran. Commit
  `.terraform.lock.hcl`, or provider updates go unnoticed.
- **Failing tests first.** If the unmutated tests fail, nothing is mutated and
  the exit code is `2`.
- **Local modules.** Modules called through `./` or `../` count for the cache,
  but only the module directory is copied into the workspace where mutants run.

## Development

```sh
make build      # bin/tfmutate
make lint       # gofmt, go vet, golangci-lint
make test       # go test -race ./...
make mutation   # gremlins; fails on any surviving or uncovered mutant
```

`make mutation BASE=origin/main` mutates only the lines changed since that
ref, as CI does. The end-to-end test runs `examples/basic` and is skipped when
`terraform` is not installed.

## License

MIT, see [LICENSE](LICENSE).
