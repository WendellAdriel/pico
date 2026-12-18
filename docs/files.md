# Project files

A Pico project can keep its manifest in `pico.yaml` instead of `composer.json`. Pico then writes `composer.json` from it, so Composer, your IDE and other tools keep reading the file they know. Run [`pico init`](/commands/init) to convert a project.

| File | Holds | Commit it |
| --- | --- | --- |
| `pico.yaml` | The manifest: name, dependencies, autoload, scripts and every other `composer.json` key. | Yes |
| `composer.json` | The manifest in Composer's format. With `pico.yaml`, Pico writes it and you don't edit it. | Yes |
| `pico.lock` | The exact versions Pico installed, with a content hash for each package. | Yes |
| `composer.lock` | The same versions in Composer's format, when `composer-lock` is on. | Yes, when you have it |
| `pico.config.yaml` | Pico's own settings. | Yes |
| `pico.auth.yaml` | The project's credentials, one entry per host. | No |

Without `pico.yaml`, `composer.json` stays the manifest and Pico reads it as Composer does. `pico.lock` and `pico.config.yaml` work the same in both kinds of project.

## pico.yaml

`pico.yaml` holds the same data as `composer.json`, with shorter spellings for the keys you edit most. This is the Laravel skeleton:

```yaml
name: laravel/laravel
description: The skeleton application for the Laravel framework.
type: project
license: MIT
keywords: [laravel, framework]

php: ^8.3

dependencies:
  laravel/framework: ^13.17
  laravel/tinker: ^3.0

dev-dependencies:
  fakerphp/faker: ^1.23
  phpunit/phpunit: ^12.5.12

stability: stable
prefer-stable: true

autoload:
  App\: app/
  Database\Factories\: database/factories/

dev-autoload:
  Tests\: tests/

config:
  sort-packages: true
  allow-plugins: [pestphp/pest-plugin, php-http/discovery]
```

The shorter spellings:

| `pico.yaml` | `composer.json` |
| --- | --- |
| `php: ^8.3` | `"require": {"php": "^8.3"}` |
| `extensions: [intl, mbstring]` | `"ext-intl": "*"` and `"ext-mbstring": "*"` in `require`. A map, such as `intl: ^2.0`, keeps a constraint. |
| `dependencies` and `dev-dependencies` | `require` and `require-dev` |
| `stability` | `minimum-stability` |
| `App\: app/` under `autoload` | `"psr-4": {"App\\": "app/"}` under `autoload`. `classmap`, `files` and the others keep their keys. |
| `dev-autoload` | `autoload-dev` |
| `- https://repo.example.com` under `repositories` | `{"type": "composer", "url": "https://repo.example.com"}` |
| `- path: ../lib` or `- vcs: https://…` | `{"type": "path", "url": "../lib"}` or `{"type": "vcs", "url": "https://…"}` |
| `allow-plugins: [a/b, c/d]` | `"allow-plugins": {"a/b": true, "c/d": true}` |
| `- Jane Doe <jane@example.com> (https://jane.dev)` under `authors` | `{"name": "Jane Doe", "email": "jane@example.com", "homepage": "https://jane.dev"}` |

Any other key, and any value without a shorter form, keeps Composer's key and shape. `require: {…}` is refused, since `dependencies` holds those packages.

Write constraints and other text as you like: `php: 8.2` and `acme/lib: 1.10` stay the strings `"8.2"` and `"1.10"`. Elsewhere, quote a value that YAML would read as something else, such as `version: "1.0"` or `"yes"`. Pico refuses anchors, aliases, tags and keys written twice, and reports the line of each problem.

### How composer.json stays in step

Before each command, Pico writes `composer.json` from `pico.yaml` when the two differ. Composer's content hash in `composer.lock` doesn't change, because the data is the same.

`pico require`, `pico remove` and `pico config` change `pico.yaml` for you. Pico keeps the comments and layout of everything they don't touch:

```shell
pico require laravel/horizon
pico config sort-packages true
```

`php` and `extensions` stay apart from `dependencies` only while they come first in `require`, since Composer's content hash depends on that order. Without `sort-packages`, `pico require ext-mbstring` adds the extension after the packages, so Pico writes `php`, the extensions and the packages together under `dependencies`, and the comments in that block are lost. Turn on `sort-packages` to keep them apart.

Commit `pico.yaml`, `composer.json` and `pico.lock` together. `pico.lock` records the `composer.json` Pico wrote, so a teammate who pulls all three can edit `pico.yaml` straight away. A project that commits no `pico.lock`, such as a library, works too: Pico treats a `composer.json` that git holds unchanged as the one it generated.

If you, or a tool, change `composer.json` by hand, the next command stops and changes nothing:

```text
  ╭─ ✗ composer.json was edited by hand ──────────────────────────────────────╮
  │ Pico generates composer.json from pico.yaml, and the two no longer match. │
  │ Nothing was changed.                                                      │
  │                                                                           │
  │ Try                                                                       │
  │ › Move the change into pico.yaml                                          │
  │ › pico init --force, to convert composer.json into pico.yaml again        │
  ╰───────────────────────────────────────────────────────────────────────────╯
```

### Another file name

`COMPOSER=api.yaml` makes `api.yaml` the manifest and writes `api.json` beside it. `COMPOSER=api.json` reads `api.json` as Composer does. Pico only picks up `pico.yaml` on its own under the default name.

## pico.lock

`pico.lock` is a YAML file with one block per package, and the `require-dev` packages under `dev`. Pico writes it; don't edit it.

```yaml
# pico.lock: written by Pico. Do not edit.
format: 2
hash: cda2add6397422fb1a2eb5b9207f1575
composer-lock: sha256-dse66AP8q09/TY62AlHwbldhmNnump4elL9jdBSh+lM=

packages:
  brick/math:
    version: 1.0.0
    ref: 2effe05d2177c451b86c6a073196a4034c02f211
    dist: https://api.github.com/repos/brick/math/zipball/2effe05d2177c451b86c6a073196a4034c02f211
    source: https://github.com/brick/math.git
    integrity: sha256-z4d36/0YYFUVutObwZDZJk4blfyahvQHb4ZTyOtkGmM=
    require: {php: ^8.2}

dev:
  phpunit/phpunit:
    version: 12.5.12
    …
```

`hash` is Composer's content hash of the manifest, and `integrity` the hash of each package's files. A lock written by `update --no-install`, by Composer or by a run that stopped early has no `integrity` yet, and the next `pico install` fills it in, from the store when `vendor/` already holds the package. In a `pico.yaml` project, `composer-json` records the `composer.json` Pico wrote.

[install](/commands/install#lock-files) explains how `pico.lock` and `composer.lock` stay in step.

## pico.config.yaml

Pico creates `pico.config.yaml` the first time it writes a lock, or when you run `pico init`:

```yaml
# Pico settings. Composer settings go in pico.yaml or composer.json.

# Also write composer.lock, so Composer and other tools can read it.
composer-lock: true

# Projects that share the store and run together. Globs relative to this file.
# workspace: []

# The PHP this project runs, from the builds Pico installs. Set it with pico php pin.
# php: "8.4"
# php-set: common
```

| Setting | Effect |
| --- | --- |
| `composer-lock` | `true` writes `composer.lock` next to `pico.lock`. A project that had a `composer.lock` before its first Pico run starts with `true`, and a new project with `false`. |
| `workspace` | The projects of a [workspace](/workspaces), as globs relative to this file. `!` leaves folders out. |
| `php` | The [PHP version](/php#choose-the-php-a-project-runs) the project runs, such as `"8.4"`. [`pico php pin`](/commands/php#pin) writes it. |
| `php-set` | The extension set of that PHP: `common`, `bulk` or `minimal`. |

Pico refuses any other key, so a typo doesn't go unnoticed. Pico 0.1.0 doesn't know `php` and `php-set` yet, so a teammate on 0.1.0 gets an error once the project sets them; they need the release after 0.1.0.

## pico.auth.yaml

`pico.auth.yaml` takes the place of the project's `auth.json`. Each host lists its credentials:

```yaml
# Credentials for this project. Never commit this file.
nova.laravel.com:
  username: me@example.com
  password: "0123"
repo.example.com:
  bearer: TOKEN
github.com:
  github-token: ghp_…
gitlab.com:
  gitlab-token: glpat-…
bitbucket.org:
  bitbucket-key: KEY
  bitbucket-secret: SECRET
codeberg.org:
  forgejo-user: me
  forgejo-token: TOKEN
git.example.com:
  certificate:
    local_cert: /path/to/cert.pem
  headers: ["X-Token: 1"]
```

| Field | Composer setting |
| --- | --- |
| `username` and `password` | `http-basic` |
| `bearer` | `bearer` |
| `github-token` | `github-oauth` |
| `gitlab-token` | `gitlab-token`, as a token or a `username` and `token` map |
| `gitlab-oauth` | `gitlab-oauth` |
| `bitbucket-key` and `bitbucket-secret` | `bitbucket-oauth`. `bitbucket-access-token` and `bitbucket-access-token-expiration` keep the token Pico or Composer fetched for that consumer. |
| `forgejo-user` and `forgejo-token` | `forgejo-token` |
| `certificate` | `client-certificate` |
| `headers` | `custom-headers` |

Pico reads `pico.auth.yaml` where Composer reads the project's `auth.json`: after the global `auth.json` and before `COMPOSER_AUTH`. When both project files exist, Pico reads `pico.auth.yaml` and warns that it ignores `auth.json`, unless `auth.json` came from [`pico auth-export`](/commands/auth-export) and still matches.

In a `pico.yaml` project, `pico config` saves credentials here and never prints them:

```shell
pico config http-basic.nova.laravel.com me@example.com PASSWORD
```

```text
 ✓ Saved credentials for nova.laravel.com in ./pico.auth.yaml
```

Pico creates the file so that only your user can read it, and adds it to `.gitignore`. `pico validate` warns when `pico.yaml` holds credentials, since you commit that file. The global `auth.json` and `config.json` in `COMPOSER_HOME` stay as they are, shared with Composer, until you run [`pico config --global --convert`](/configuration#global-settings-in-yaml), which adds `auth.yaml` and `config.yaml` beside them.
