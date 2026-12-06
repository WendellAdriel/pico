# Configuration

Pico reads and writes Composer's configuration files, so a setting you change with `pico config` is the same setting Composer sees, and the reverse.

Most settings only take effect once the feature that uses them lands. For example, `sort-packages` is stored now, but nothing sorts packages until `pico require` exists. The [compatibility page](/compatibility#config-keys) lists each setting and the phase that puts it to use.

## Where settings live

| File | Holds |
| --- | --- |
| `composer.json`, under `config` | Settings for one project. |
| `COMPOSER_HOME/config.json` | Global settings for every project. |
| `auth.json` next to either file | Credentials: `http-basic`, `bearer`, `github-oauth`, `gitlab-oauth`, `gitlab-token`, `bitbucket-oauth`, `forgejo-token`, `client-certificate`, and `custom-headers`. |
| `pico.yaml`, under `config` | Settings for a project whose manifest is `pico.yaml`. |
| `pico.auth.yaml` | Credentials for a `pico.yaml` project, in place of its `auth.json`. |
| `pico.config.yaml` | Pico's own settings. See [Project files](/files#pico-config-yaml). |

Project settings override global ones. The `COMPOSER_AUTH` environment variable adds credentials as JSON, and other `COMPOSER_*` variables override single settings, such as `COMPOSER_PROCESS_TIMEOUT` for `process-timeout`.

`COMPOSER_HOME` defaults to the same directory Composer uses. On Linux and macOS, that is `$XDG_CONFIG_HOME/composer` (usually `~/.config/composer`) when an `XDG_` variable is set or `/etc/xdg` exists, and `~/.composer` otherwise. Run `pico config --global home` to see yours.

When Pico creates `config.json` or `auth.json`, only your user can read it (mode `0600`). It writes the whole file at once, so an interrupted write never leaves half a file.

## Read a setting

```shell
pico config sort-packages
pico config --global process-timeout
pico config --source process-timeout
pico config --list
```

`--source` shows which file or variable a value came from. `--list` shows every setting with its current value. Paths ending in `-dir` print relative to the project, and `--absolute` prints them in full.

In a terminal, `pico config --list` groups the settings into panels: Paths, Install, Cache, Network and security, Policy and audit, Auth, Repositories, and Other. Each row shows the value and where it comes from, such as `default`, `./composer.json`, `global config`, or an environment variable. Default values are dimmed. Under the panels, a line counts the settings and where the ones that aren't defaults come from. Tokens and passwords are masked, so the list is safe to share in a screenshot:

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

Credentials go to `auth.json`, never to `composer.json` or `config.json`. In a `pico.yaml` project they go to `pico.auth.yaml`, which Pico adds to `.gitignore`. Use `--global` to keep them out of the project directory. The confirmation names the host and file, never the secret:

```text
 ✓ Saved credentials for repo.example.org in ./auth.json
```

## Edit project properties

`pico config` also reads and changes most top-level properties of `composer.json`, or of `pico.yaml` in a project that has one:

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

A `vcs` repository reads the packages from a Git, Mercurial, Subversion or Fossil repository, and Pico picks the tool from the URL, as Composer does. The types `git`, `hg`, `svn`, `fossil` and `perforce` name the tool yourself. Pico runs the tool's own command, such as `svn` or `p4`, so it must be installed. When it is missing, Pico says which one to install.

## Global settings in YAML

```shell
pico config --global --convert
```

`--convert` writes `config.yaml` next to your global `config.json`, with the settings at the top level and comments allowed. When your home has an `auth.json`, it also writes `auth.yaml` from it, with one entry per host as in [`pico.auth.yaml`](/files#pico-auth-yaml). The preview masks every credential:

```text
  pico  config  --global --convert · ~/.config/composer

  ╭─ config.yaml ──────────────────────────────────────────────╮
  │ # Global settings. Pico writes config.json from this file. │
  │ process-timeout: 600                                       │
  │ sort-packages: true                                        │
  │ preferred-install:                                         │
  │   acme/*: source                                           │
  │   "*": dist                                                │
  ╰────────────────────────────────────────────────────────────╯

  ╭─ auth.yaml ─────────────────────────────────────────────────╮
  │ # Global credentials. Pico writes auth.json from this file. │
  │ github.com:                                                 │
  │   github-token: ••••••                                      │
  │ repo.example.org:                                           │
  │   username: deploy                                          │
  │   password: ••••••                                          │
  ╰─────────────────────────────────────────────────────────────╯

  ╭─ ✓ Created config.yaml and auth.yaml ────────────────────────────────────────────────────────╮
  │ From now on Pico writes config.json and auth.json from config.yaml and auth.yaml before each │
  │ command. Changes Composer makes to config.json and auth.json are merged back, with your      │
  │ comments kept. Only you can read auth.yaml (mode 0600).                                      │
  │                                                                                              │
  │ Try                                                                                          │
  │ › pico config --global --list                                                                │
  ╰──────────────────────────────────────────────────────────────────────────────────────────────╯
```

From then on, `config.yaml` is the file to edit. Before each command, Pico writes `config.json` from it, so Composer on the same machine sees the same settings. When `config.json` changed since Pico last wrote it, for example through `composer config -g`, Pico first merges that change into `config.yaml`, keeps your comments, and says which settings it merged. `pico config --global KEY VALUE` keeps both files in step.

Pico remembers what it last wrote to `config.json` in a `pico` folder inside `data-dir` (`COMPOSER_DATA_DIR` overrides it). If that record is missing, `config.yaml` wins.

`auth.yaml` works the same way for credentials. Before each command, Pico writes `auth.json` from it, readable by your user only. Credentials that Composer adds to `auth.json`, such as a token it saved after asking for it, are merged back into `auth.yaml`, and Pico names the hosts, never the secrets. `pico config --global http-basic.repo.example.org USER PASSWORD` writes `auth.yaml`, then `auth.json`. If the record is missing, `auth.yaml` wins for the hosts it has, and a credential only `auth.json` has is merged in rather than dropped.

Run `--convert` again after you create an `auth.json` to add `auth.yaml`. When both YAML files exist, or there is no `auth.json` to convert, `--convert` stops with "Nothing to convert". When `auth.json` holds something `auth.yaml` cannot, such as a setting that is not a credential, `--convert` still creates `config.yaml`, keeps `auth.json` as it is, and names the setting to fix.

If `config.yaml` or `auth.yaml` has an error, Pico warns and keeps using the JSON file as it is until you fix it. The same happens when the JSON file changes outside Pico into something the YAML file cannot hold, and then the warning names the setting to fix in the JSON file. A credential change you make with `pico config --global` fails until then, since it cannot reach `auth.json`.

Pico never creates `config.yaml` or `auth.yaml` on its own, so a home you share with Composer changes only when you run `--convert`.

## Open the file in an editor

```shell
pico config --editor
pico config --global --editor
pico config --global --auth --editor
```

Pico opens the file in `$EDITOR`. When it is not set, Pico uses the first editor it finds among `editor`, `vim`, `vi`, `nano`, `pico`, and `ed`.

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

## Terminal status

In a color terminal, Pico tells the terminal whether a command is working, waiting for an answer, done, or failed, as Composer does. It uses the OSC 7501 program status sequence, plus the OSC 9;4 progress sequence in Windows Terminal, ConEmu, Ghostty 1.2 or later, and iTerm2 3.6.6 or later. Piped output and `--no-ansi` get neither.

Set `COMPOSER_TERMINAL_STATUS=off` to turn this off, or list the sequences to send, such as `COMPOSER_TERMINAL_STATUS=7501,9;4`.

## Pico's package store

Pico keeps every package it downloads in one store shared by all your projects, and puts the files into each project's `vendor/` from there. The store lives in `$XDG_DATA_HOME/pico/store` (usually `~/.local/share/pico/store`) on Linux and in `~/Library/Application Support/pico/store` on macOS. Set `PICO_STORE_DIR` to move it. [`pico store`](/commands/store) shows what it holds and manages it.

By default, Pico clones files into `vendor/` where the filesystem supports it (btrfs, XFS, APFS). A clone is a private file that shares disk space with the store until either one changes, so a change in one project's `vendor/` never reaches another project.

On filesystems that can't clone, such as ext4 and NTFS, Pico hardlinks files from the store instead. For ten copies of a Laravel project on ext4, links take the disk use from 930 MB to 284 MB, and a warm install from 83 ms to 62 ms. Pico tries a clone and a link once per install, on a small test file, and copies when neither works, for example when the store and the project are on different filesystems.

`PICO_STORE_MODE` overrides the choice:

- `copy` gives each project private files: clones where the filesystem supports them, copies otherwise.
- `hardlink` links files even where Pico could clone them.

```shell
export PICO_STORE_MODE=copy
pico install
```

The new mode applies to the packages the next install writes.

### Hardlinks

A hardlink is the same file in two places, so it comes with risks:

- Changing a file in `vendor/` in place, with an editor or a patch tool that writes into the file, changes it in the store and in every project that links it. So does `chmod` or `touch`.
- Tools that replace a file (write a new one, then rename it over the old one) keep the change in that project, as do deleting a file and `pico install` itself.
- Executable files are always copied, because a linked file shares its permissions with the store.
- Linked files carry a fixed modification time between 1980 and 2020, derived from their content. PHP's opcache and other tools still see a new time when a package changes, because different content has a different time.

Before Pico links a file into a project, it checks the store's copy. A file whose permissions or time changed, but whose content is the same, is restored. A file whose content changed is removed from the store, and Pico downloads that package again, with a warning. Projects that already linked the changed file keep it until you reinstall the package there. Pico doesn't notice a change that keeps the file's size, permissions and time, which only happens when a tool restores the old time on purpose.

If you edit files in `vendor/` in place, set `PICO_STORE_MODE=copy`.
