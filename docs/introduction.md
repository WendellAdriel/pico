# Introduction

Pico is a fast, modern package manager for PHP applications. It reads and writes the same files as Composer: `composer.json`, `vendor/`, and `composer.lock` when the project keeps one. So any project that uses Composer can use Pico, and you can switch a project between the two without changing anything else. [Migrating from Composer](/getting-started/migrating) shows how.

Pico is a single Go binary. A no-op install takes 70 ms where Composer takes 1,035 ms, and [Performance](/performance) has the full measurements. It also does three things Composer doesn't do on its own: a [store](/store) that keeps one copy of each package for all your projects, [workspaces](/workspaces) that run commands across the projects of a monorepo, and [patching](/commands/patch) of dependencies without a plugin.

Pico targets Composer 2.11.4. Each Composer behavior is tracked on the [compatibility page](/compatibility), with its status in Pico.

## What Pico does

Pico covers every Composer 2.11.4 command. Among them:

- `pico install`, `pico update`, `pico require` and `pico remove` resolve, lock and install packages with Composer's results, through a package store shared by all your projects. See [install](/commands/install), [update](/commands/update), [require](/commands/require) and [remove](/commands/remove).
- `pico dump-autoload` writes Composer's autoloader, and `pico reinstall` puts back a clean copy of installed packages. See [dump-autoload](/commands/dump-autoload) and [reinstall](/commands/reinstall).
- `pico validate` checks `composer.json` and the lock, `pico check-platform-reqs` checks your PHP and extensions against what the packages need, and `pico show` lists and describes the installed, locked and platform packages. See [validate](/commands/validate), [check-platform-reqs](/commands/check-platform-reqs) and [show](/commands/show).
- Every command runs the project's scripts at Composer's lifecycle points, and `pico run-script` runs them yourself. See [Scripts](/scripts) and [run-script](/commands/run-script).
- Composer plugins and the installers they add run as in Composer, once `allow-plugins` allows them. See [Plugins](/plugins).
- `pico audit` checks the installed packages against security advisories, updates audit the new lock, and the `policy` setting blocks insecure, abandoned or too recent versions during resolution, as in Composer.
- Install, update and reinstall apply the patches cweagans/composer-patches reads, and `pico patch` makes new ones. See [patch](/commands/patch).
- `pico config` reads and changes settings, credentials, repositories, and `composer.json` properties in the same files as Composer, and `pico global` runs any command in the global project. See [Configuration](/configuration) and [global](/commands/global).
- `pico init`, `pico create-project`, `pico bump`, `pico outdated`, `pico search`, `pico depends` and `pico prohibits`, and the other inspection commands work against Packagist and your own repositories. See the command pages in the sidebar.
- Packages install from Git, Mercurial, Subversion, Fossil and Perforce repositories, from path repositories, and from archives.
- `pico self-update` updates Pico itself from its GitHub releases. See [self-update](/commands/self-update).
- Every Composer 2.11.4 command, alias, argument, and option is registered, and `pico list` and `pico help COMMAND` show them. The global options work as in Composer: `--working-dir`, `--no-interaction`, `--quiet`, `--verbose`, `--ansi` and `--no-ansi`, `--no-cache`, `--profile`, `--help`, and `--version`.

## What Pico does not do

- **Windows.** Pico runs on Linux and macOS. On Windows, use it inside WSL.

The [compatibility page](/compatibility) has the status of each Composer feature.

## Differences from Composer

Pico names itself where Composer names itself, for example in `pico --version` and in command descriptions, and its terminal output has its own layout and colors. Files, environment variables, and package names keep their Composer names: `composer.json`, `COMPOSER_HOME`, and so on. [Differences from Composer](/differences) lists every deliberate difference.
