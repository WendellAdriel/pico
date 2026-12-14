# Contributing to Pico

Thanks for helping. Bug reports, fixes and documentation changes are all welcome. For a new feature or a larger change, open an issue first, so we can agree on the approach before you write the code.

## Set up

You need Go 1.27.5, Git, and PHP 8.1 or later for the parity tests. Pico supports Linux and macOS only, so develop on one of them.

```shell
git clone https://github.com/WendellAdriel/pico.git
cd pico
bash scripts/vcs-tools.sh   # svn, hg, fossil and Perforce, which the VCS tests need
make build                  # writes bin/pico
```

## Check your change

```shell
make check    # formatting, lint, gohawk, go mod verify, every test and govulncheck
make parity   # only the parity suite, which runs Pico and the pinned Composer release side by side
```

`make check` needs golangci-lint and gohawk at the versions in `.golangci-lint-version` and `.gohawk-version`, and govulncheck.

The tests fail, rather than skip, when the VCS tools or the sandbox they need are missing. `scripts/vcs-tools.sh` installs the tools on Linux x86_64 and macOS arm64 only. On another machine, install them yourself, or run `make check PICO_REQUIRE_VCS_TOOLS=0 PICO_REQUIRE_SANDBOX=0` to let those tests skip. `make test-race` runs the tests with the race detector.

## The parity rule

Pico must do what Composer 2.11.3 does: the same resolved versions, the same files in `vendor/`, the same scripts at the same points. When output is piped, or with `--no-ansi` or `--format`, it must print Composer's bytes, except that Composer's name becomes Pico's. `cli.PicoWording` does that rewrite, and the parity tests apply it to Composer's output before they compare. A change to that behavior needs a parity case in `tests/parity` that compares Pico with Composer, and a deliberate difference needs an entry in `tests/parity/inventory/differences.json`, which generates the [compatibility page](https://picophp.dev/compatibility).

In a color terminal, Pico has its own layout and wording, and never names Composer where Composer would name itself.

## Commits and pull requests

Write commit subjects in the imperative, with a conventional prefix and no body, as the history does:

```text
fix: wrap the usage under a boxed error at word boundaries
feat: show the banner on about, init, create-project and --version
docs: describe the Pico banner in place of the ASCII logo
```

Keep each commit focused and each pull request about one change. Before you open one:

1. Run `make check`, and `make parity` when the change touches what Pico installs, writes or prints.
2. Add a test that fails without your change.
3. Update the docs in `docs/` when behavior changes.
4. Describe in the pull request what changed and why, and how you checked it.

By contributing, you agree that your work is licensed under the [MIT license](../LICENSE).
