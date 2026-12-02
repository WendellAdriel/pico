# Quickstart

Pico accepts the same command lines as Composer. Today you can install and update a project's packages, explore the commands and their options, and read or change configuration.

## Install and update packages

```shell
pico install
pico update
```

See [install](/commands/install) and [update](/commands/update) for the lock files Pico writes and what they don't support yet.

## Keep the manifest in YAML

```shell
pico init
```

`pico init` converts `composer.json` into `pico.yaml`, and Pico writes `composer.json` from it from then on. In a folder without `composer.json`, it starts a new project. See [Project files](/files) for the format.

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

In a color terminal, every command draws Pico's own layout. The first line is a header with the command and what it works on, such as the lock file or the packages you named, and warnings come after it. The dependency commands (`install`, `update`, `require`, `remove`, `reinstall`, `patch` and `patch-commit`) show a spinner and a progress bar while they work, then a step per stage, the package changes in a panel and a summary line with the time taken.

```text
  pico  install  pico.lock

  ✓ Lock file fits this platform

  ╭─ Changes · 1 install · 1 update ─────────────╮
  │ + acme/lib         1.1.0  extracting archive │
  │ ↑ acme/dependency  1.0.0 → 2.0.0             │
  ╰──────────────────────────────────────────────╯

  ✓ Autoloader generated

  1 installed  ·  1 updated  ·  42 ms
```

Commands that report, such as `show`, `validate`, `check-platform-reqs`, `audit`, `config --list` and `run-script --list`, draw their results on stdout the same way, as panels and trees, and end with a summary line and a card with the next step. Panels fit the terminal's width.

Warnings, errors and notes appear as cards in Pico's own words. Cards name the files your project uses: `pico.yaml`, or `composer.json` in a project without one, and `pico.lock`, or `composer.lock` when the project writes it. An error card says what went wrong and, under **Try**, what to run next:

```text
  ╭─ ✗ Pico can't find versions that work together ─────────────────────────╮
  │ • pico.yaml requires laravel/framework ^11, which                       │
  │   laravel/framework[v11.0.0, ..., v11.57.1] fits.                       │
  │ • laravel/framework[v11.0.0, ..., v11.33.2] needs symfony/console ^7.0, │
  │   but symfony/console[v7.0.0, ..., v7.4.23] doesn't fit pico.yaml's ^5. │
  │ • laravel/framework[v11.34.0, ..., v11.57.1] needs symfony/console      │
  │   ^7.0.3, but symfony/console[v7.0.3, ..., v7.4.23] doesn't fit         │
  │   pico.yaml's ^5.                                                       │
  │                                                                         │
  │ Try                                                                     │
  │ › pico require symfony/console:^7.0 if that version suits you           │
  ╰─────────────────────────────────────────────────────────────────────────╯
```

Warnings from one step share a single amber card. Details that only `-v` shows take one muted line each instead of a card.

When the output is piped or colors are off (`--no-ansi`, `NO_COLOR`), every command prints Composer's text instead, so scripts and CI logs read the same lines as with Composer. `--format=json`, exit codes, `-q` and `-vvv` work as in Composer in both cases: `-v` and `-vv` add detail rows to Pico's layout, and `-vvv` prints Composer's debug text. `--no-progress` keeps the layout without the spinner and bar.

## Change configuration

```shell
pico config --list
pico config --global process-timeout 600
```

`pico config` works on the same files as Composer. See [Configuration](/configuration) for every form.

## Mistyped commands

Pico resolves abbreviations as Composer does, so `pico inst` means `pico install`. If a name matches no command, Pico suggests the closest ones it can run. In an interactive terminal it offers to run the only close match.

## Commands that are not built yet

A command that Pico does not run yet stops with an error and exit code 1. In a color terminal:

```text
  ╭─ ✗ Pico can't run browse yet ─────────────────────────────────────╮
  │ Pico adds commands a few at a time, and this one isn't ready yet. │
  ╰───────────────────────────────────────────────────────────────────╯
```

Piped, or with `--no-ansi`, the message is `The "browse" command is not implemented in Pico yet.`

The [compatibility page](/compatibility) shows what is done.
