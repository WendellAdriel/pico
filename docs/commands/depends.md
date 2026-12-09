# depends and prohibits

```shell
pico depends vendor/package
pico prohibits vendor/package 2.0
```

`pico depends` lists the installed packages that require a package, and what they require of it. `pico why` is the same command.

```text
  pico  depends  acme/log

  ╭─ Why acme/log is installed ──────────────────╮
  │ composer.json         requires acme/log ^1.0 │
  │ acme/http      1.0.0  requires acme/log ^1.0 │
  │ acme/test      1.0.0  requires acme/log *    │
  │ acme/web       1.0.0  requires acme/log ^1.0 │
  ╰──────────────────────────────────────────────╯

  4 requirements
```

`pico prohibits` takes a package and a version, and lists what stops that version from being installed: packages that require another version of it, packages that conflict with it, and the requirements of that version your project does not meet. `pico why-not` is the same command.

```text
  pico  prohibits  acme/http 2.0

  ╭─ What prevents acme/http 2.0 ───────────────────────────────────╮
  │ acme/log       1.0.0  requires acme/http ^1.0                   │
  │ acme/test      1.0.0  conflicts acme/http >=2.0                 │
  │ acme/web       1.0.0  requires acme/http ^1.0                   │
  │ acme/http      2.0.0  requires php >=99 but 8.5.12 is installed │
  │ acme/http      2.0.0  requires acme/log ^2.0                    │
  │ composer.json         requires acme/log ^1.0                    │
  ╰─────────────────────────────────────────────────────────────────╯

  6 blockers

  ╭─ i Not what you expected? ────────────────╮
  │ A dry run shows what the solver would do. │
  │                                           │
  │ Try                                       │
  │ › pico update "acme/http:2.0" --dry-run   │
  ╰───────────────────────────────────────────╯
```

`prohibits` exits with code 1 when it finds something in the way, and suggests a dry run of `pico require`, for a package `composer.json` requires, or of `pico update`, for the full picture. Piped, or with `--no-ansi`, both commands print Composer's columns.

## Options

| Option | Effect |
| --- | --- |
| `-r`, `--recursive` | Follow each dependent up to the root package. |
| `-t`, `--tree` | Draw the dependents as a tree. It implies `--recursive`. |
| `--locked` | Read the lock instead of `vendor/`. |

A package installed under another name, through `replace` or `provide`, counts as that package.
