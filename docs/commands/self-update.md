# self-update

```shell
pico self-update
```

`pico self-update` replaces the running `pico` binary with the latest Pico release from GitHub. Its alias is `selfupdate`. Pico downloads the binary for your system, checks it against the release's `checksums.txt`, and keeps the old binary as a backup before it swaps them.

```text
  pico  self-update  v0.1.0 → v0.2.0 · stable

  ✓ Downloaded pico_linux_amd64 v0.2.0 (11.8 MB)
  ✓ Checksum matches checksums.txt
  ✓ Backed up v0.1.0 to ~/.local/share/composer/pico

  ✓ Updated to v0.2.0  ·  2.3 s

  ╭─ ✓ Pico v0.1.0 → v0.2.0 ──────────────────────────────────────────────╮
  │ /usr/local/bin/pico now runs v0.2.0. The release notes are on GitHub. │
  │                                                                       │
  │ Try                                                                   │
  │ › pico self-update --rollback                                         │
  ╰───────────────────────────────────────────────────────────────────────╯
```

A download that doesn't match `checksums.txt` is deleted, and the binary is left unchanged. Piped, or with `--no-ansi`, Pico prints one line for the version it installs and one for the rollback command.

Pico updates itself only. It never downloads `composer.phar`, and it never reads or writes Composer's own update files.

## A specific version

```shell
pico self-update 0.1.0
```

Give a version to install that release instead of the latest one, with or without the leading `v`. Pico publishes tagged releases only, so a commit hash fails.

## Channels

Pico has two channels: `stable`, the default, and `preview`, which also takes GitHub pre-releases. `--preview` and `--stable` switch the channel and update from it, and `--set-channel-only` switches it without downloading anything. Pico remembers the channel in the `update-channel` file of its folder in [`data-dir`](/configuration).

When you are on the stable channel and a newer preview is out, Pico says so after it finds nothing newer to install.

## Rolling back

```shell
pico self-update --rollback
```

Each update keeps the replaced binary in Pico's folder of `data-dir`, such as `~/.local/share/composer/pico`. `--rollback` puts back the newest backup after it checks the backup against its own release's `checksums.txt`. A backup that changed since Pico wrote it is not restored.

`--clean-backups` removes the older backups during an update. When Pico is already current, it keeps the newest one so you can still roll back.

## Where Pico is installed

Pico replaces the binary it runs from, with links resolved. Set `PICO_SELF_UPDATE_TARGET` to update another copy. When Homebrew installed Pico, `self-update` stops and suggests `brew upgrade pico`, and when Pico can't write to the binary's folder, it stops before downloading anything.

## Options

| Option | What it does |
|---|---|
| `--rollback`, `-r` | Puts back the newest backup. |
| `--clean-backups` | Removes older backups. |
| `--no-progress` | Hides the download progress bar. |
| `--stable`, `--preview` | Switches the channel and updates from it. |
| `--set-channel-only` | Switches the channel and stops. |

Composer's `--snapshot`, `--1`, `--2`, `--2.2` and `--update-keys` are registered, but Pico has no such channels or signing keys, so they fail with exit code 1. The [compatibility page](/compatibility#deliberate-differences) lists them.
