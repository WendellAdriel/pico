# fund

```shell
pico fund
```

`pico fund` lists the funding links your dependencies publish, grouped by vendor and then by package. A GitHub profile link becomes its sponsors page.

```text
  pico  fund

  ╭─ acme ───────────────────────────────────────────╮
  │ lib, tool  https://github.com/sponsors/acme-team │
  │ other      https://example.org/<b>fund</b>       │
  ╰──────────────────────────────────────────────────╯

  ╭─ beta ───────────────────────────────────────────╮
  │ pkg        https://beta.example/fund             │
  │            https://github.com/beta/pkg           │
  ╰──────────────────────────────────────────────────╯

  4 packages from 2 vendors accept funding  ·  thank you for supporting them
```

As in Composer, the links come from each package's default branch in your repositories when it has any, and from the installed release otherwise. `--format=json` prints the same data as JSON. Piped, or with `--no-ansi`, `fund` prints Composer's text.
