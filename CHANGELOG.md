# Changelog

## 0.0.1

Initial release.

- Mutation testing for Terraform modules: applies small changes (mutants) to
  the `.tf` files and checks that `terraform test` detects each one.
- Four operator groups: `core` (validations and preconditions), `security`
  (security attributes, KMS keys, `sse_algorithm`), `tags` (tag maps and
  prefixed tag keys) and `contract` (postconditions, checks, asserts,
  `nullable`).
- Mutants that make the module fail `terraform validate` are reported as
  `INVALID` instead of killed or survived.
- `--version` prints the release version (`dev` for local builds).
- Declared equivalent mutants, kept in a plain text file with a reason each.
- Parallel runs (`-j`), per-run timeout, on-disk verdict cache and a baseline
  check that stops the run when the unmutated suite already fails.
- Scoping with `--since REF` (changed lines) and `--files`.
- `--matrix` report of duplicate, subsumed and never-killing tests.
- `--list` prints the mutants as JSON lines without running terraform.
- Optional `.tfmutate.hcl` project settings, searched upwards from the module.
