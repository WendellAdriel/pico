# Quickstart

Pico accepts the same command lines as Composer. Today you can install and update a project's packages, explore the commands and their options, and read or change configuration.

## Install and update packages

```shell
pico install
pico update
```

See [install](/commands/install) and [update](/commands/update) for the lock files Pico writes and what they don't support yet.

## List the commands

```shell
pico list
```

This shows every command and its aliases, grouped by purpose: dependencies, inspecting packages, project tasks, configuration, and Pico itself. Add `--raw` for one command per line, or `--format=json` for machine-readable output in Composer's structure:

```shell
pico list --format=json
```

## Read a command's help

```shell
pico help require
pico require --help
```

Both show the description, usage, arguments, options, global options, and the longer help text for `require`. `--format` accepts `txt`, `json`, `xml`, and `md` here too.

## Use the global options

The global options behave as in Composer:

| Option | Effect |
| --- | --- |
| `-d DIR`, `--working-dir=DIR` | Run as if started in `DIR`. Pico stops with an error if `DIR` does not exist. |
| `-n`, `--no-interaction` | Never ask a question. Pico also stops asking when stdin is not a terminal or `COMPOSER_NO_INTERACTION` is set. |
| `-q`, `--quiet` | Print nothing except errors. |
| `-v`, `-vv`, `-vvv` | Print more detail. `SHELL_VERBOSITY` sets the same levels. |
| `--ansi`, `--no-ansi` | Force colors on or off. Without them, Pico colors only terminal output and respects `NO_COLOR`. |
| `--no-cache` | Do not read or write the cache. |
| `--profile` | Print memory use and run time when the command ends. |

## Terminal output and scripts

In a color terminal, the dependency commands (`install`, `update`, `require`, `remove`, `reinstall`, `dump-autoload`, `patch` and `patch-commit`) draw Pico's own layout on stderr: a spinner and a progress bar while they work, then a step per stage, one aligned row per package and a summary line with the time taken.

```text
 pico  install

  ✓ Lock file fits this platform
  Packages  1 install · 1 update
    + acme/lib         1.1.0  extracting archive
    ↑ acme/dependency  1.0.0 → 2.0.0
  ✓ Autoloader generated

  1 installed · 1 updated in 42 ms
```

`show`, `validate` and `check-platform-reqs` draw their results on stdout the same way, as tables, panels and trees.

When the output is piped or colors are off (`--no-ansi`, `NO_COLOR`), every command prints Composer's text instead, so scripts and CI logs read the same lines as with Composer. `--format=json`, exit codes, `-q` and `-vvv` work as in Composer in both cases: `-v` and `-vv` add detail rows to Pico's layout, and `-vvv` prints Composer's debug text. `--no-progress` keeps the layout without the spinner and bar.

## Change configuration

```shell
pico config --list
pico config --global process-timeout 600
```

`pico config` works on the same files as Composer. See [Configuration](/configuration) for every form.

## Mistyped commands

Pico resolves abbreviations as Composer does, so `pico inst` means `pico install`. If a name matches no command, Pico suggests the closest ones. In an interactive terminal it offers to run the only close match.

## Commands that are not built yet

A command that Pico does not run yet stops with an error and exit code 1:

```text
The "browse" command is not implemented in Pico yet.
```

The [compatibility page](/compatibility) shows what is done.
