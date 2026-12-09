# outdated

```shell
pico outdated
pico outdated vendor/package
```

`pico outdated` lists the installed packages that have a newer release in your repositories, with the installed version, the latest version and the description. It is `pico show --latest --outdated`, and every option below works the same on `show`, except the short forms `-a` and `-p`, which mean `--available` and `--platform` there.

```text
  pico  outdated

  ╭─ Required by composer.json ──────────────────────────────╮
  │ acme/dep    1.0.0  → 1.2.0  minor  A dependency          │
  │ acme/lib    1.0.0  → 2.0.0  major  A library             │
  │ acme/old    1.0.0  → 1.1.0  minor  Replaced by acme/new  │
  │   ! abandoned, use acme/new instead                      │
  │ acme/tool   1.0.0  → 1.0.4  patch  A dev tool            │
  │ acme/zero   0.1.0  → 0.2.0  major  Before 1.0            │
  ╰──────────────────────────────────────────────────────────╯

  ╭─ Pulled in by other packages ────────────────────────────╮
  │ acme/trans  1.0.0  → 1.1.0  minor  Pulled in by acme/dep │
  ╰──────────────────────────────────────────────────────────╯

  4 safe updates  ·  2 major updates  ·  1 abandoned

  ╭─ i Next steps ──────────────────────────────────────────────────────╮
  │ Try                                                                 │
  │ › pico update  installs the updates your constraints allow          │
  │ › pico why-not acme/lib 2.0.0  shows what holds a major update back │
  ╰─────────────────────────────────────────────────────────────────────╯
```

In a color terminal each update is labeled `patch`, `minor` or `major`, the summary counts them, and a card names the `pico update` that installs the updates your constraints allow. Piped, or with `--no-ansi`, `outdated` prints Composer's legend and its `!` and `~` markers:

```text
Legend:
! patch or minor release available - update recommended
~ major release available - update possible

Direct dependencies required in composer.json:
acme/dep   1.0.0 ! 1.2.0 A dependency
acme/lib   1.0.0 ~ 2.0.0 A library
```

## Options

| Option | Effect |
| --- | --- |
| `-a`, `--all` | List every installed package with its latest version, not only the outdated ones. |
| `-D`, `--direct` | List only the packages that `composer.json` requires. |
| `--locked` | Compare the packages in the lock instead of `vendor/`. |
| `--no-dev` | Leave out the packages only `require-dev` needs. |
| `-M`, `--major-only` | List only packages with a newer major release. |
| `-m`, `--minor-only` | List only packages with a newer release within their major version. |
| `-p`, `--patch-only` | List only packages with a newer patch release within their minor version. |
| `-A`, `--sort-by-age` | Show how old each installed release is and sort the oldest first. |
| `--ignore=PACKAGE` | Leave a package out. Accepts `*` wildcards and can be repeated. |
| `--cooldown-period=PERIOD` | Override `policy.cooldown.period` for this run. `0` turns the cooldown off. |
| `--ignore-platform-req=REQ`, `--ignore-platform-reqs` | Consider releases whose PHP or extension requirements your platform does not meet. |
| `-f`, `--format=json` | Print the list as JSON. |
| `--strict` | Exit with code 1 when a package is outdated. |

The latest version is the newest release your `minimum-stability` allows, whatever the constraint in `composer.json`. A release that needs a newer PHP than the platform has is skipped, unless you ignore that requirement.
