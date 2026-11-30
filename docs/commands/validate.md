# validate

```shell
pico validate
```

`pico validate` checks `composer.json` against Composer's schema and rules, and checks that the lock matches it. In a color terminal it shows the result in a panel, with errors marked `✗` and warnings marked `!`. Piped, or with `--no-ansi`, it prints the same lines as `composer validate`, so CI scripts that read its output or exit code keep working.

To check another file, pass its path:

```shell
pico validate path/to/composer.json
```

## What it reports

- **Errors.** `composer.json` breaks the schema or the package rules, such as a reserved package name or an invalid version constraint.
- **Publish errors.** The file works for a project but can't be published as a package, for example without a `description`.
- **Warnings.** Advice such as a missing license, a deprecated SPDX license identifier, a duplicate key, a package in both `require` and `require-dev`, or a constraint without an upper bound.
- **Lock errors.** The lock is older than `composer.json`, or a required package isn't in it. Without `composer.lock`, Pico checks `pico.lock`. With the `lock` setting off, there's no lock to check.

## Exit codes

| Code | Meaning |
| --- | --- |
| 0 | Valid, possibly with warnings. |
| 1 | Warnings, with `--strict`. |
| 2 | Errors, including publish and lock errors unless you turn those checks off. |
| 3 | The file is missing or can't be read. |

A plugin that listens to the `command` event and returns `false` makes `validate` exit with code 1 at least, as in Composer.

## Options

| Option | Effect |
| --- | --- |
| `--strict` | Exit with code 1 for warnings. |
| `--no-check-publish` | Don't report publish errors. |
| `--no-check-lock` | Show lock problems as warnings, which `--strict` ignores. |
| `--check-lock` | Accepted as in Composer. Lock problems are already errors by default, and with the `lock` setting off there's no lock to check. |
| `--no-check-all` | Don't warn about constraints that are too strict or have no upper bound. |
| `--no-check-version` | Don't warn about a `version` field. |
| `-A`, `--with-dependencies` | Also validate the `composer.json` of every installed package. |

## Differences from Composer

- Pico reads `time` values in RFC 3339 and the common `YYYY-MM-DD HH:MM:SS` forms. A date only PHP understands isn't reported as invalid.
