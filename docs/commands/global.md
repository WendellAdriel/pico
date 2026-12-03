# global

```shell
pico global require acme/tool
```

`pico global` runs another Pico command in your global project, the one in your Composer home directory. Use it for tools you want on every project, such as a code style fixer. Any unique start of the name works too, such as `pico g`.

```text
  pico  global repo  ~/.config/composer · add acme vcs https://github.com/acme/foo

  ╭─ Repositories ────────────────────────────╮
  │ +  acme  vcs  https://github.com/acme/foo │
  ╰───────────────────────────────────────────╯

  ╭─ ✓ Added repository acme ────────────────╮
  │ Repositories are searched top to bottom. │
  │                                          │
  │ Try                                      │
  │ › pico global update                     │
  ╰──────────────────────────────────────────╯
```

The header names the home directory, then the command shows its usual output under it. Its Try lines start with `pico global`, so you can run them as they are. Piped, or with `--no-ansi`, Pico prints Composer's `Changed current directory to …` line first.

The global project follows the same rules as any other: it can use a `pico.yaml` or a `composer.json`. Pico creates the home directory when it doesn't exist yet.

## Where the home is

Pico uses the `COMPOSER_HOME` environment variable when it's set. Otherwise the home is `%APPDATA%\Composer` on Windows and, elsewhere, `~/.config/composer` on systems that follow the XDG layout or `~/.composer`, whichever exists. It's the same folder Composer uses. `pico config --global home` prints it.

To run your global tools from anywhere, add the global `vendor/bin` to your `PATH`. `pico global config bin-dir --absolute` prints it. Until you do, `pico global require`, `install` and `update` end with a reminder when the packages have binaries:

```text
  ╭─ i Global binaries ──────────────────────────────────────────────────────────────────╮
  │ Add ~/.config/composer/vendor/bin to your PATH to run acme/tool's binaries anywhere. │
  ╰──────────────────────────────────────────────────────────────────────────────────────╯
```

## Options

Pass options before or after the command name. Pico hands them all to that command:

```shell
pico global --no-ansi show
pico global update --dry-run
```

The `COMPOSER` environment variable doesn't apply to the global project, so a project-specific manifest name never leaks into it.
