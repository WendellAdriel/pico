# licenses

```shell
pico licenses
```

`pico licenses` lists the license of the root package and of each installed dependency.

```text
  pico  licenses

  ╭─ Dependencies (6) ─────────────────────────────────────╮
  │ acme/branch   dev-main 0123456  BSD-3-Clause           │
  │ acme/devtool  1.0.0             GPL-3.0-only           │
  │ acme/dual     1.2.0             MIT, Apache-2.0        │
  │ acme/mit      1.0.0             MIT                    │
  │ acme/none     2.0.0             none                   │
  │ acme/odd      1.0.0             <comment>Odd</comment> │
  ╰────────────────────────────────────────────────────────╯

  acme/app is MIT  ·  6 licenses  ·  1 without a license
```

Piped, or with `--no-ansi`, it prints Composer's table under the root package's name, version and licenses.

## Options

| Option | Effect |
| --- | --- |
| `-f`, `--format=json` | Print the root package and the dependencies as JSON. |
| `-f`, `--format=summary` | Count the packages that use each license. |
| `--no-dev` | Leave out the packages only `require-dev` needs. |
| `--locked` | Read the lock instead of `vendor/`. |
