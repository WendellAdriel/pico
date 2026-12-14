# Scripts

Pico runs the scripts in `composer.json` as Composer 2.11.4 does: at the same points of each command, with the same environment, and with the same exit codes. A `pico.yaml` project defines them under `scripts` in the same shape.

::: warning
A script runs whatever command the project defines, with your user's permissions. Pico can't undo what a script does: when a command fails, Pico puts back packages and files it changed itself, but not changes a script made. In a project you don't trust, pass `--no-scripts`.
:::

## Events

Each command fires these events, in this order. A script listens to an event by its name, and package events fire once per package operation.

| Command | Events |
| --- | --- |
| `install` | `pre-install-cmd`, `pre-operations-exec`, `pre-package-install` and the other package events, `pre-autoload-dump`, `post-autoload-dump`, `post-install-cmd` |
| `update`, `require`, `remove` | `pre-update-cmd`, then the same events as `install`, ending with `post-update-cmd` |
| `reinstall` | `pre-install-cmd`, the package events, `pre-autoload-dump`, `post-autoload-dump`, `post-install-cmd` |
| `dump-autoload` | `pre-autoload-dump`, `post-autoload-dump` |

With `--dry-run`, only `pre-operations-exec` runs. `--no-scripts` skips every script, and `COMPOSER_SKIP_SCRIPTS=post-install-cmd,pre-autoload-dump` skips the events it lists.

## What a script can be

```json
{
    "scripts": {
        "test": "phpunit",
        "lint": ["@php vendor/bin/pint --test", "@test"],
        "post-install-cmd": "App\\Setup::afterInstall",
        "greet": "App\\Console\\GreetCommand"
    }
}
```

- **A shell command.** It runs in the project folder, with the `bin-dir` folder (`vendor/bin` by default) first on `PATH`.
- **`@php`.** Runs PHP with Composer's `memory_limit`, `allow_url_fopen` and `disable_functions` values. Pico uses `PHP_BINARY` when it names a PHP binary, and otherwise `php` from `PATH`.
- **`@composer` or `composer ...`.** Runs Pico itself, so a nested `@composer show` lists what this run installed.
- **`@putenv NAME=value`.** Sets a variable for the scripts that follow.
- **`@other-script`.** Runs another script, with the arguments given to it.
- **A static method or a Symfony command class.** Pico runs it with PHP, in a process that loads Composer's own classes, so `Composer\Script\Event` and the package and installer events work as in Composer. Pico unpacks these classes into its [package store](/store) the first time a project needs them.

## Running scripts yourself

```shell
pico run-script test
pico test
pico run-script --list
```

Every script that isn't an event becomes a command of its own, so `pico test` runs the `test` script. Arguments after the name reach the script: `pico test -- --filter=Users`. `scripts-descriptions` describes a script in `pico list` and `pico run-script --list`, and `scripts-aliases` gives it more names. See [run-script](/commands/run-script).

A script that names a Symfony command class, such as `"greet": "App\\Console\\GreetCommand"`, becomes that command: `pico greet` runs the class, and `pico list` and `pico help` show its description, arguments and options. The class may also have no namespace, such as `"greet": "GreetCommand"`, when the project's `autoload` rules load it. `pico run-script greet` then runs `GreetCommand` as a shell command, as Composer does, because only a namespaced class runs through `run-script`.

## Environment

- `COMPOSER_DEV_MODE` is `1`, or `0` under `--no-dev`.
- `COMPOSER_BINARY` is the path of the running Pico.
- `COMPOSER_DEBUG_EVENTS=1` prints each event as it fires, with its listeners.
- `process-timeout`, 300 seconds by default, limits each script. `--timeout` on `run-script` overrides it, and `0` means no limit.

## In the terminal

In a color terminal, each script shows as a line under the step it runs in, such as `› post-install-cmd php artisan package:discover`. A script that asks a question or draws its own output gets the terminal for as long as it runs. Piped output and `--no-ansi` print Composer's `> command` lines instead.

Ctrl-C reaches the script, and Pico stops once the script ends. If the script started just as you pressed Ctrl-C and is still running a second later, Pico sends it the Ctrl-C itself. Any other signal, such as the `SIGTERM` that `docker stop` sends, passes on to the script, and Pico exits as soon as the script's shell stops.

When a script fails, the command stops with the script's exit code. The card names the script and the event, says whether the command changed anything before the script ran, and shows the command to run again with `--no-scripts`. `post-install-cmd` and `post-update-cmd` run after Pico writes the lock files, so a failure there leaves them in place. A failed `pre-update-cmd` in `require` or `remove` also puts `composer.json` and the lock files back, as Composer does.
