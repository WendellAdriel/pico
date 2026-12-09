# check-platform-reqs

```shell
pico check-platform-reqs
```

`pico check-platform-reqs` checks that the PHP on your `PATH` and its extensions meet the platform requirements of the installed packages and of `composer.json`. Unlike `pico install`, it ignores the `platform` setting, so it tells you about the machine you run it on. Run it in CI or on a server before you deploy.

In a color terminal it prints one row per requirement, marked `✓` or `✗`, with the version found and, for a failing requirement, what it needs and which package asks for it:

```text
  pico  check-platform-reqs  vendor/

  ╭─ Platform ───────────────────────────────────╮
  │ ✓  ext-json   8.3.6                          │
  │ ✗  ext-redis  missing  needs ^6.0 · acme/app │
  │ ✓  php        8.3.6                          │
  ╰──────────────────────────────────────────────╯

  2 met  ·  1 not met
```

Piped, or with `--no-ansi`, it prints Composer's table:

```text
ext-json  8.3.6                                                                                                 success
ext-redis n/a   acme/app requires ext-redis ([>= 6.0.0.0-dev < 7.0.0.0-dev]) acme/app requires ext-redis (^6.0) missing
php       8.3.6                                                                                                 success
```

A package that provides or replaces an extension, such as a polyfill, counts too, and the row names it.

## Exit codes

| Code | Meaning |
| --- | --- |
| 0 | Every requirement is met. |
| 1 | A requirement fails, such as a PHP version that is too old. |
| 2 | A required extension is missing. |

## Options

| Option | Effect |
| --- | --- |
| `--no-dev` | Leave out the `require-dev` packages and requirements. |
| `--lock` | Read the packages from the lock instead of `vendor/`. Without `vendor/`, Pico reads the lock anyway. |
| `-f`, `--format=json` | Print the results as JSON. |

Without `composer.lock`, Pico reads the packages that `pico.lock` records.
