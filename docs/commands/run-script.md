# run-script

```shell
pico run-script test
```

`pico run-script` runs a script from `composer.json`, or the scripts listening to an event such as `post-install-cmd`, as Composer does. `pico run` is the same command. Scripts that aren't events are also commands of their own, so `pico test` runs the `test` script. [Scripts](/scripts) explains what a script can be and when each event fires.

Arguments after the script's name reach it. Put `--` before arguments that start with a dash:

```shell
pico run-script test -- --filter=Users
```

Without a script name in an interactive terminal, Pico lists the scripts and asks which one to run.

In a terminal, `pico run-script --list` shows the scripts and the events they hook in two panels. A script without a description shows its commands, dimmed:

```text
  pico  run-script  composer.json · 2 scripts

  ╭─ Scripts ────────────────────────────────────╮
  │ test              Runs the test suite        │
  │ lint              vendor/bin/pint --test     │
  ╰──────────────────────────────────────────────╯

  ╭─ Event hooks ────────────────────────────────╮
  │ post-update-cmd   2 commands                 │
  ╰──────────────────────────────────────────────╯

  2 scripts  ·  1 event hook

  ╭─ i Run a script ───────╮
  │ Try                    │
  │ › pico run-script test │
  │ › pico test            │
  ╰────────────────────────╯
```

Running a script prints a header, each command as it starts, and a line with the time taken when the script succeeds. Piped, or with `--no-ansi`, both print what Composer prints.

## Options

| Option | Effect |
| --- | --- |
| `-l`, `--list` | List the scripts with their descriptions. |
| `--timeout=SECONDS` | Stop a script that runs longer. `0` means no limit. The default is the `process-timeout` setting. |
| `--dev` | Run with dev mode on, the default. `COMPOSER_DEV_MODE` is `1`. |
| `--no-dev` | Run with dev mode off. `COMPOSER_DEV_MODE` is `0`. |

## Exit codes

The command exits with the code of the script that failed, and with `1` when the script isn't defined. A PHP callback that throws exits with the exception's code, or `1` when it has none.
