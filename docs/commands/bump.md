# bump

```shell
pico bump
```

`pico bump` raises the lower bound of each requirement to the version your lock holds, so an update can never move a package below what you already run. Without a lock it uses the installed versions. It changes only the lower bound: `^1.0` becomes `^1.4.1`, and `~2.0.3` becomes `~2.0.7`.

```text
  pico  bump  composer.json

  ╭─ Constraints ────────────────────────╮
  │ require  acme/lib  ^1.0    →  ^1.4.1 │
  │ require  acme/log  ~2.0.3  →  ~2.0.7 │
  ╰──────────────────────────────────────╯

  ✓ 2 constraints bumped  ·  composer.json updated  ·  pico.lock hash refreshed
```

Pico writes the new constraints into your manifest, `pico.yaml` included, and records the manifest's new hash in the lock, so `pico install` doesn't report the lock as out of date. Constraints bump can't raise without changing what else they allow, such as `2.4.*`, `>2.2` or a `dev-` branch, stay as they are.

If the lock no longer matches the manifest, bump stops with exit code 2. Run `pico update` first.

## Libraries

Raising a library's lower bounds narrows what its users can install with it, so bump warns when the project isn't of type `project`. A library can still bump its dev requirements, which its users never install:

```shell
pico bump --dev-only
```

## Options

| Option | What it does |
|---|---|
| `<packages>` | Bumps only the packages named. Wildcards such as `acme/*` work. |
| `--dev-only`, `-D` | Bumps only `require-dev`. |
| `--no-dev-only`, `-R` | Bumps only `require`. |
| `--dry-run` | Shows the changes without writing them, and exits 1 when there are any, so CI can check that constraints are up to date. |

## Bump after every update

`pico update --bump-after-update` bumps the packages the update installed or updated. Pass `dev` or `no-dev` to keep to one section. The `bump-after-update` setting does the same for every update:

```shell
pico config bump-after-update true
```
