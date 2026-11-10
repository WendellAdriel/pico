# Pico

Pico is a package manager for PHP that aims to read and write the same files as Composer: `composer.json`, `composer.lock`, and `vendor/`. No command does that yet. It is a single Go binary, so it starts without PHP. The goal is that you can switch a project between Composer and Pico without changing anything else.

Pico targets Composer 2.11.2. Each Composer behavior is tracked on the [compatibility page](/compatibility), with its status in Pico.

## Current status

Pico is in early development and has no release yet. Today it has the command line itself:

- Every Composer 2.11.2 command, alias, argument, and option is registered. `pico list` and `pico help COMMAND` show them in Pico's own terminal layout. The `json`, `xml`, and `md` formats and `--raw` keep Composer's structure, with descriptions that name Pico instead of Composer.
- The global options work as in Composer: `--working-dir`, `--no-interaction`, `--quiet`, `--verbose`, `--ansi` and `--no-ansi`, `--no-cache`, `--profile`, `--help`, and `--version`.
- `pico config` reads and changes settings, credentials, repositories, and `composer.json` properties in the same files as Composer. See [Configuration](/configuration).
- When the current directory has no `composer.json`, Pico offers the one in a parent directory, and it warns before running as root.
- Commands that are not built yet stop with an error and exit code 1. They never pretend to succeed.

Installing packages comes in later phases. Until then, keep using Composer for real projects.

## Differences from Composer

Pico names itself where Composer names itself, for example in `pico --version` and in command descriptions, and its terminal output has its own layout and colors. Files, environment variables, and package names keep their Composer names: `composer.json`, `COMPOSER_HOME`, and so on. The [compatibility page](/compatibility#deliberate-differences) lists every deliberate difference.
