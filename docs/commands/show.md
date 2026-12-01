# show

```shell
pico show
pico show vendor/package
```

`pico show` lists the installed packages with their versions and descriptions. Descriptions are cut to fit the terminal width. `pico info` is the same command.

```text
  pico  show

  ╭─ Installed packages (8) ──────────────────────────╮
  │ acme/branch  dev-main  A branch                   │
  │ acme/dep     1.0.0     A dependency               │
  │ acme/lib     1.0.0     A library                  │
  │ acme/old     1.0.0     Replaced by acme/new       │
  │ acme/plat    1.0.0     Needs a newer PHP from 2.0 │
  │ acme/tool    1.0.0     A dev tool                 │
  │ acme/trans   1.0.0     Pulled in by acme/dep      │
  │ acme/zero    0.1.0     Before 1.0                 │
  ╰───────────────────────────────────────────────────╯
```

That is the layout in a color terminal. Piped, or with `--no-ansi`, `show` prints Composer's columns:

```text
acme/dep  1.0.3 Helpers for acme/lib
acme/lib  1.2.0 A library with a rather long description that does not fit ...
acme/tool 3.1.0 Dev tool
```

A name with a `*`, such as `pico show 'acme/*'`, filters the list. A name without one shows that package's details: description, versions, license, source, dist, install path, autoload rules, requirements, suggestions, provides, conflicts and replaces. A second argument picks a version by constraint, such as `pico show acme/devpkg 1.x-dev`.

## What to list

| Option | Effect |
| --- | --- |
| `--locked` | List the packages in the lock instead of `vendor/`. Without `composer.lock`, Pico reads `pico.lock`. |
| `-p`, `--platform` | List PHP, its extensions and libraries, with the `platform` setting applied. |
| `-s`, `--self` | Show the root package. With `--locked` or `--installed`, add it to the list. |
| `-D`, `--direct` | List only the packages that `composer.json` requires. |
| `--no-dev` | Leave out the packages only `require-dev` needs. |

## How to print it

| Option | Effect |
| --- | --- |
| `-N`, `--name-only` | Print only the names. |
| `-P`, `--path` | Print where each package is installed. |
| `-t`, `--tree` | Draw the requirements of each package that `composer.json` requires, down to the packages that need nothing else. |
| `-f`, `--format=json` | Print the list, the details or the tree as JSON. |
| `-A`, `--sort-by-age` | Sort the list by release date, oldest first. |

`--strict` exits with code 1 when an outdated package is listed, and without `--latest` whenever the list has packages, as Composer does.

## Latest versions

| Option | Effect |
| --- | --- |
| `-l`, `--latest` | Add the latest version from your repositories next to each installed one. |
| `-o`, `--outdated` | Like `--latest`, but list only the packages with a newer release. |
| `--all` | List the installed packages and every package your repositories offer, or every version of one package. |
| `-a`, `--available` | List only the packages your repositories offer. |

`--ignore`, `--major-only`, `--minor-only`, `--patch-only`, `--cooldown-period`, `--ignore-platform-req` and `--ignore-platform-reqs` narrow the latest versions as on [`outdated`](/commands/outdated), which is `show --latest --outdated`.

## Differences from Composer

When a package's folder is missing, `--path` prints `null` for it in the list, where Composer stops with an error.
