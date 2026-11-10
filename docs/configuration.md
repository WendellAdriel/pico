# Configuration

Pico reads and writes Composer's configuration files, so a setting you change with `pico config` is the same setting Composer sees, and the reverse.

Most settings only take effect once the feature that uses them lands. For example, `sort-packages` is stored now, but nothing sorts packages until `pico require` exists. The [compatibility page](/compatibility#config-keys) lists each setting and the phase that puts it to use.

## Where settings live

| File | Holds |
| --- | --- |
| `composer.json`, under `config` | Settings for one project. |
| `COMPOSER_HOME/config.json` | Global settings for every project. |
| `auth.json` next to either file | Credentials: `http-basic`, `bearer`, `github-oauth`, `gitlab-oauth`, `gitlab-token`, `bitbucket-oauth`, `forgejo-token`, `client-certificate`, and `custom-headers`. |

Project settings override global ones. The `COMPOSER_AUTH` environment variable adds credentials as JSON, and other `COMPOSER_*` variables override single settings, such as `COMPOSER_PROCESS_TIMEOUT` for `process-timeout`.

`COMPOSER_HOME` defaults to the same directory Composer uses. On Linux and macOS, that is `$XDG_CONFIG_HOME/composer` (usually `~/.config/composer`) when an `XDG_` variable is set or `/etc/xdg` exists, and `~/.composer` otherwise. On Windows, it is `%APPDATA%\Composer`. Run `pico config --global home` to see yours.

When Pico creates `config.json` or `auth.json`, only your user can read it (mode `0600`). It writes the whole file at once, so an interrupted write never leaves half a file.

## Read a setting

```shell
pico config sort-packages
pico config --global process-timeout
pico config --source process-timeout
pico config --list
```

`--source` shows which file or variable a value came from. `--list` shows every setting with its current value. Paths ending in `-dir` print relative to the project, and `--absolute` prints them in full.

In a terminal, `pico config --list` groups the settings into panels: Paths, Install, Cache, Network and security, Policy and audit, Auth, Repositories, and Other. Each row shows the value and where it comes from, such as `default`, `./composer.json`, `global config`, or an environment variable. Default values are dimmed. Tokens and passwords are masked, so the list is safe to share in a screenshot:

```text
╭─ Auth ───────────────────────────────────────────────────────────╮
│ github.com         github-oauth  ghp•••••            global auth │
│ repo.example.org   http-basic  deploy  •••••         ./auth.json │
╰──────────────────────────────────────────────────────────────────╯
```

A single value prints alone, and an array or object prints as indented JSON.

When the output goes to a pipe or a file, or with `--no-ansi`, Pico prints exactly what Composer prints, so scripts keep working:

```shell
VENDOR_DIR=$(pico config vendor-dir)
pico config --list | grep process-timeout
```

## Change a setting

```shell
pico config sort-packages true
pico config --global process-timeout 600
pico config --unset sort-packages
```

Pico checks the value the same way Composer does and rejects one that does not fit, such as `process-timeout abc`. After a change, it confirms on stderr, and `-q` hides the line:

```text
 ✓ Set process-timeout to 600 in ./composer.json
```

## Store credentials

```shell
pico config http-basic.repo.example.org USERNAME PASSWORD
pico config --global github-oauth.github.com TOKEN
pico config --global bearer.repo.example.org TOKEN
```

Credentials go to `auth.json`, never to `composer.json` or `config.json`. Use `--global` to keep them out of the project directory. The confirmation names the host and file, never the secret:

```text
 ✓ Saved credentials for repo.example.org in ./auth.json
```

## Edit project properties

`pico config` also reads and changes most top-level properties of `composer.json`:

```shell
pico config name acme/app
pico config description "Billing service"
pico config extra.deploy.region eu-west-1
pico config --json extra.deploy '{"region": "eu-west-1", "replicas": 2}'
pico config --unset extra.deploy
```

`--json` decodes the value as JSON, and `--merge` merges it into the current value. Both work only for the keys that `pico help config` lists.

## Add a repository

```shell
pico config repositories.internal composer https://repo.example.org
pico config --append repositories.mirror vcs https://git.example.org/acme/lib
pico config repositories.packagist.org false
```

New repositories go first, so Pico checks them before the others. `--append` puts the repository last instead. Setting `packagist.org` to `false` turns Packagist off.

## Open the file in an editor

```shell
pico config --editor
pico config --global --editor
pico config --global --auth --editor
```

Pico opens the file in `$EDITOR`. When it is not set, Pico uses the first editor it finds among `editor`, `vim`, `vi`, `nano`, `pico`, and `ed`, or Notepad on Windows.

## Use another file

```shell
pico config --file packages/api/composer.json name acme/api
```

`--file` reads and writes the given `composer.json` or `config.json`. The `COMPOSER` environment variable changes the project's file name for every command, as in Composer.

## Projects in a parent directory

When the current directory has no `composer.json`, Pico looks for one in the parent directories, up to your home directory. If it finds one, it asks whether to use it. The `use-parent-dir` setting changes this:

| Value | Behavior |
| --- | --- |
| `prompt` | Ask each time. This is the default. Without a terminal, Pico prints a hint and stays in the current directory. |
| `true` | Change to that directory without asking. |
| `false` | Never look in parent directories. |

```shell
pico config --global use-parent-dir true
```

## Running as root

Pico warns when it runs as root and asks whether to continue, as Composer does. In a session without a terminal, it disables plugins for safety. Set `COMPOSER_ALLOW_SUPERUSER=1` to allow root without the warning, for example in a container build.
