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

## Options

| Option | Effect |
| --- | --- |
| `-l`, `--list` | List the scripts with their descriptions. |
| `--timeout=SECONDS` | Stop a script that runs longer. `0` means no limit. The default is the `process-timeout` setting. |
| `--dev` | Run with dev mode on, the default. `COMPOSER_DEV_MODE` is `1`. |
| `--no-dev` | Run with dev mode off. `COMPOSER_DEV_MODE` is `0`. |

## Exit codes

The command exits with the code of the script that failed, and with `1` when the script isn't defined. A PHP callback that throws exits with the exception's code, or `1` when it has none.
