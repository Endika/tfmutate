# Changelog

## [1.4.3](https://github.com/Endika/tfmutate/compare/v1.4.2...v1.4.3) (2026-12-17)


### Bug Fixes

* **cli:** print a one-line hint instead of the whole help on a usage error ([950b149](https://github.com/Endika/tfmutate/commit/950b149923d24ea36938c66b2467fa75a69fd350))
* **cli:** validate operator groups once when parsing flags and config, with positions ([0099431](https://github.com/Endika/tfmutate/commit/00994315ac7191a14d1f234d57fa448aa56e06d8))

## [1.4.2](https://github.com/Endika/tfmutate/compare/v1.4.1...v1.4.2) (2026-12-17)


### Bug Fixes

* **cli:** let a flag override both cache variables and catch report paths that differ only in spelling ([5559170](https://github.com/Endika/tfmutate/commit/5559170ba760acb2f57e18f6b62e533925adcd60))

## [1.4.1](https://github.com/Endika/tfmutate/compare/v1.4.0...v1.4.1) (2026-12-17)


### Bug Fixes

* **report:** keep the pass rule in the domain, never round a score up, and name modules by path ([c10efec](https://github.com/Endika/tfmutate/commit/c10efec859e62b9e6e2819abcdf9f6500a369221))

## [1.4.0](https://github.com/Endika/tfmutate/compare/v1.3.0...v1.4.0) (2026-12-17)


### Features

* **cli:** add --fail-under and TFMUTATE_* environment variables for gradual adoption ([af09e2a](https://github.com/Endika/tfmutate/commit/af09e2a269c1f3f2a35d956a5c0f101cbafa5037))
* package tfmutate as a GitHub Action and a GitLab CI template with a verified installer ([3ccdc8e](https://github.com/Endika/tfmutate/commit/3ccdc8eaf51123cd69a74bd714779ce135f276be))

## [1.3.0](https://github.com/Endika/tfmutate/compare/v1.2.0...v1.3.0) (2026-12-16)


### Features

* **cli:** run several modules in one invocation and discover them with --recursive ([d527520](https://github.com/Endika/tfmutate/commit/d52752054c151546490af7ac43b074ad8cfa1cae))

## [1.2.0](https://github.com/Endika/tfmutate/compare/v1.1.2...v1.2.0) (2026-12-16)


### Features

* **cli:** write json, junit, gitlab, sarif, github and markdown reports with --report ([d499278](https://github.com/Endika/tfmutate/commit/d4992786952eec8f66560bd5f9ab19a404f28620))

## [1.1.2](https://github.com/Endika/tfmutate/compare/v1.1.1...v1.1.2) (2026-12-16)


### Bug Fixes

* **adapters:** keep referenced runs and exact test ids when isolating runs for --matrix ([cae6307](https://github.com/Endika/tfmutate/commit/cae63078b25eda3b8d37154ee62b95966c392429))

## [1.1.1](https://github.com/Endika/tfmutate/compare/v1.1.0...v1.1.1) (2026-12-16)


### Bug Fixes

* **adapters:** copy local modules called through ../ into the workspace ([295a965](https://github.com/Endika/tfmutate/commit/295a9650cfea9bbdab03e82aed37502cd15893fb))

## [1.1.0](https://github.com/Endika/tfmutate/compare/v1.0.2...v1.1.0) (2026-12-16)


### Features

* **operators:** swap condition operators on the AST so they need no surrounding spaces ([46397bd](https://github.com/Endika/tfmutate/commit/46397bd0b5691e3202f07e37e6e6e2e2fe9c31d3))

## [1.0.2](https://github.com/Endika/tfmutate/compare/v1.0.1...v1.0.2) (2026-12-16)


### Performance Improvements

* **app:** let a free worker take the next pending mutant ([b3f92d0](https://github.com/Endika/tfmutate/commit/b3f92d02e091336a96eacdfc36013a9e11d12d2e))

## [1.0.1](https://github.com/Endika/tfmutate/compare/v1.0.0...v1.0.1) (2026-12-16)


### Bug Fixes

* **adapters:** stop terraform with SIGINT so providers survive to clean up ([a94110a](https://github.com/Endika/tfmutate/commit/a94110a175e8204d4d51f6f22720a4eec60222a4))

## [1.0.0](https://github.com/Endika/tfmutate/compare/v0.1.3...v1.0.0) (2026-12-16)


### ⚠ BREAKING CHANGES

* **config:** remove the security_attributes_extra alias
* **equivalents:** accept only entries separated by " | "

### Code Refactoring

* **config:** remove the security_attributes_extra alias ([94a250a](https://github.com/Endika/tfmutate/commit/94a250a794b49f3bef5487d543867fd2d18e3c02))
* **equivalents:** accept only entries separated by " | " ([1b199a6](https://github.com/Endika/tfmutate/commit/1b199a65489d0235d0b20221dfed2083ea0ad929))

## [0.1.3](https://github.com/Endika/tfmutate/compare/v0.1.2...v0.1.3) (2026-12-16)


### Bug Fixes

* **adapters:** check the parsed file and its body type before reading run blocks ([dd01e34](https://github.com/Endika/tfmutate/commit/dd01e3465aea40409207c849c546650f650e94d0))

## [0.1.2](https://github.com/Endika/tfmutate/compare/v0.1.1...v0.1.2) (2026-12-16)


### Bug Fixes

* **cache:** leave git metadata out of the fingerprint and the workspace copy ([506151f](https://github.com/Endika/tfmutate/commit/506151fe1ca9e8c6cd6cc5fc6230d73ff56208a8))

## [0.1.1](https://github.com/Endika/tfmutate/compare/v0.1.0...v0.1.1) (2026-12-16)


### Bug Fixes

* **git:** detect test changes of a module at the repository root ([634aaee](https://github.com/Endika/tfmutate/commit/634aaee68f341cf7972a4d68d5d6e08376d3a7ff))
* **git:** keep nested module files out of the changed lines ([b5a59e4](https://github.com/Endika/tfmutate/commit/b5a59e4fff7cd74c7a16bce1b50e759067c65538))

## [0.1.0](https://github.com/Endika/tfmutate/compare/v0.0.1...v0.1.0) (2026-12-16)


### Features

* **config:** configure each operator with operator blocks ([a181e13](https://github.com/Endika/tfmutate/commit/a181e13cf12ecb2f8622df1af4495ce33eb99fe0))
* **operators:** add number, contains, regex anchor and affix core operators ([33d9205](https://github.com/Endika/tfmutate/commit/33d9205b26b4d9dd4945f0ee9f7944c3afd94fea))
* **operators:** add opt-in AWS value, extended flip and open CIDR operators ([cc94d28](https://github.com/Endika/tfmutate/commit/cc94d2804b8c8e1da9d0b3ff2e2856e9b0119fbb))
* **operators:** add opt-in logic group with ternary, expression, depends_on and ignore_changes operators ([ed246bf](https://github.com/Endika/tfmutate/commit/ed246bfc3c826c782ba33b331eb41f7cdc74be12))
* **operators:** add opt-in variable default, optional default and type operators ([a5ce6c8](https://github.com/Endika/tfmutate/commit/a5ce6c893a815450846f5fb07bbc9080a2b56d79))


### Bug Fixes

* **config:** accept only literal values and tighten swaps parsing ([f54c4af](https://github.com/Endika/tfmutate/commit/f54c4af4f0c211c7285baaa7d18586645402dd06))
* **equivalents:** keep reading compact entries as before ([1c2e924](https://github.com/Endika/tfmutate/commit/1c2e924e5f07d5d656a12773c39a01e872bbfd3d))
* **operators:** drop logic mutants that duplicate others and narrow depends_on ([ecc1985](https://github.com/Endika/tfmutate/commit/ecc19858a15555f974584c5da5cd1d5e6a8047c9))
* **operators:** keep every mutant description declarable ([898d22b](https://github.com/Endika/tfmutate/commit/898d22be5e16620f5b392dd5652a5787bfc9345e))
* **operators:** make mutant descriptions unique and single-line ([c0ed1f0](https://github.com/Endika/tfmutate/commit/c0ed1f0794c4ecc4fbff10db01d30826f995df6d))
* **operators:** narrow security value swaps and open CIDR to meaningful sites ([3e6dfea](https://github.com/Endika/tfmutate/commit/3e6dfea4bb3eeff308d0087e9e4377475823a479))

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
