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
