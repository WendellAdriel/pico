# Pico

Pico is a package manager for PHP that reads and writes the same files as Composer: `composer.json`, `composer.lock`, and `vendor/`. It is a single Go binary, so it starts without PHP. The goal is that you can switch a project between Composer and Pico without changing anything else.

Pico targets Composer 2.11.3. Each Composer behavior is tracked on the [compatibility page](/compatibility), with its status in Pico.

## What works today

Pico is in early development and has no release yet. Today you can use it for these commands:

- `pico install`, `pico update`, `pico require` and `pico remove` resolve, lock and install packages with Composer's results, through a package store shared by all your projects. See [install](/commands/install), [update](/commands/update), [require](/commands/require) and [remove](/commands/remove).
- `pico dump-autoload` writes Composer's autoloader, and `pico reinstall` puts back a clean copy of installed packages. See [dump-autoload](/commands/dump-autoload) and [reinstall](/commands/reinstall).
- `pico validate` checks `composer.json` and the lock, `pico check-platform-reqs` checks your PHP and extensions against what the packages need, and `pico show` lists and describes the installed, locked and platform packages. See [validate](/commands/validate), [check-platform-reqs](/commands/check-platform-reqs) and [show](/commands/show).
- Every command runs the project's scripts at Composer's lifecycle points, and `pico run-script` runs them yourself. See [Scripts](/scripts) and [run-script](/commands/run-script).
- Install, update and reinstall apply the patches cweagans/composer-patches reads, and `pico patch` makes new ones. See [patch](/commands/patch).
- `pico config` reads and changes settings, credentials, repositories, and `composer.json` properties in the same files as Composer. See [Configuration](/configuration).
- Every Composer 2.11.3 command, alias, argument, and option is registered, and `pico list` and `pico help COMMAND` show them. The global options work as in Composer: `--working-dir`, `--no-interaction`, `--quiet`, `--verbose`, `--ansi` and `--no-ansi`, `--no-cache`, `--profile`, `--help`, and `--version`.

## Not supported yet

Pico stops with an error instead of doing part of the work, so a missing feature never looks like a success.

- **Plugins.** Plugins and custom installers stop the command unless you pass `--no-plugins`. cweagans/composer-patches 2 is the exception, because Pico applies its patches itself.
- **Security audits and block lists.** `pico update` skips the audit and says so, and `pico install --audit` stops. Package block lists and the release cooldown are not applied.
- **Mercurial, Subversion, Fossil and Perforce.** Repositories and sources of these types stop with an error. Git, path and archive packages work.
- **Some options.** `update --interactive`, `update --bump-after-update`, the interactive package search of `require`, and the `--latest`, `--outdated`, `--all` and `--available` modes of `show` stop with an error.
- **Other commands.** `outdated`, `search`, `why`, `create-project` and the other commands not listed above stop with an error and exit code 1.
- **macOS and Windows.** Pico builds for both, but it is only tested on Linux so far.

Until Pico has what your project needs, keep Composer at hand. The [compatibility page](/compatibility) has the status of each Composer feature.

## Differences from Composer

Pico names itself where Composer names itself, for example in `pico --version` and in command descriptions, and its terminal output has its own layout and colors. Files, environment variables, and package names keep their Composer names: `composer.json`, `COMPOSER_HOME`, and so on. The [compatibility page](/compatibility#deliberate-differences) lists every deliberate difference.
