# exec

```shell
pico exec phpstan -- analyse src
```

`pico exec` runs a binary from your project: one of your dependencies' binaries in the bin-dir (`vendor/bin` by default), or one of the `bin` entries in your own manifest. Pico puts the bin-dir on `PATH`, runs the binary in the folder you ran Pico from, and exits with the binary's exit code. On a terminal it prints nothing of its own, so the binary's output is all you see. Piped, a failing binary adds Composer's `Script … returned with error code N` line.

Put `--` before the binary's own options. Without it, Pico reads options such as `--memory-limit` as its own.

## Picking a binary

Run `pico exec` without a binary name to pick one. On a terminal you can type to filter the list, move with the arrow keys, and press enter to run the highlighted binary. Esc cancels without running anything.

When Pico can't ask, for example with `--no-interaction`, it lists the binaries instead.

## Listing the binaries

`--list` (`-l`) lists the binaries and where each comes from.

```text
  pico  exec  composer.json · --list

  ╭─ Binaries ────────────────╮
  │ pest          vendor/bin  │
  │ php-cs-fixer  vendor/bin  │
  │ phpstan       vendor/bin  │
  │ console       project bin │
  ╰───────────────────────────╯

  4 binaries  ·  1 project bin, 3 from vendor/bin

  ╭─ i Run a binary ───────────╮
  │ Try                        │
  │ › pico exec pest -- <args> │
  ╰────────────────────────────╯
```

When there are no binaries, `pico exec` fails and suggests installing a package that has some.

## Global binaries

`pico global exec <binary>` runs a binary from your global project. The binary still runs in the folder you ran Pico from, not in the global project's folder.

## Options

| Option | What it does |
|---|---|
| `--list`, `-l` | Lists the binaries instead of running one. |
