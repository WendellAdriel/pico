# Migrating from Composer

Pico reads and writes Composer's own files, so moving a project to Pico takes one command and changes nothing in your code. Your teammates can keep using Composer on the same project, and you can go back to Composer whenever you like.

## Install your project with Pico

[Install Pico](/getting-started/installation), then run it where you run Composer today:

```shell
cd my-app
pico install
```

The first install reads `composer.lock`, writes `pico.lock` next to it with the same versions, and leaves `composer.lock` as it is. From then on Pico keeps both lock files in step, so Composer still finds a current `composer.lock`. [install](/commands/install#lock-files) has the details.

Your scripts run at the same points as with Composer, and plugins load once `allow-plugins` allows them, as in Composer. See [Scripts](/scripts) and [Plugins](/plugins).

## Swap the commands

Every Composer command has a Pico command with the same name, arguments and options:

| Composer | Pico |
| --- | --- |
| `composer install` | `pico install` |
| `composer update monolog/monolog` | `pico update monolog/monolog` |
| `composer require --dev phpunit/phpunit` | `pico require --dev phpunit/phpunit` |
| `composer dump-autoload -o` | `pico dump-autoload -o` |
| `composer test` | `pico test` |

Settings, credentials and environment variables keep their Composer names and files: `COMPOSER_HOME`, `auth.json`, `config.json`. The [compatibility page](/compatibility) tracks every command, option and setting.

## Commit pico.lock

Commit `pico.lock` with `composer.json` and `composer.lock`. It records a content hash for every package, so each install can check that a download has the same files as the one you locked.

In CI, `pico install --frozen` installs exactly what the lock files say and fails with exit code 4 when they are missing or out of date. [Pico in CI](/ci) shows a full job, with the store cached between runs.

## Move the manifest to pico.yaml

This step is optional. `pico init` converts `composer.json` into `pico.yaml`, which holds the same data with shorter keys and keeps your comments:

```shell
pico init
```

From then on you edit `pico.yaml`, and Pico writes `composer.json` from it before each command. Composer, your IDE and other tools keep reading `composer.json`. [Project files](/files) shows the format.

## Going back to Composer

Run `composer install` as before. `composer.json` is always there in Composer's format, and so is `composer.lock` while `composer-lock` is on, as it is for a project that had one, so Composer needs nothing from Pico. When Composer changes `composer.lock`, the next Pico command imports it into `pico.lock`. With `composer-lock` off, there is no `composer.lock`, so `composer install` resolves the dependencies again and writes one, and Pico keeps installing from `pico.lock` and leaves that file alone. Turn `composer-lock` on before you switch if Composer should install the versions Pico locked. With `pico.yaml`, run `pico auth-export` to write your credentials back to `auth.json`, edit `composer.json` directly from then on, and delete `pico.yaml`, `pico.lock`, `pico.config.yaml` and `pico.auth.yaml`.
