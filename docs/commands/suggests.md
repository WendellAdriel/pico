# suggests

```shell
pico suggests
pico suggests vendor/package
```

`pico suggests` lists the packages your project and its direct dependencies suggest and that are not installed yet, with the reason each one gives.

```text
  pico  suggests

  ╭─ acme/devtool suggests ───────────────────╮
  │ acme/profiler                             │
  ╰───────────────────────────────────────────╯

  ╭─ acme/lib suggests ───────────────────────╮
  │ acme/cache     Faster lookups             │
  ╰───────────────────────────────────────────╯

  ╭─ acme/web suggests ───────────────────────╮
  │ acme/cache     Caches pages fast          │
  │ acme/log       <info>Logs</info> requests │
  ╰───────────────────────────────────────────╯

  3 suggested packages

  ╭─ i 1 more suggestion from indirect dependencies ──╮
  │ Try                                               │
  │ › pico suggests --all  lists them too             │
  ╰───────────────────────────────────────────────────╯
```

Package names limit the list to what those packages suggest. Piped, or with `--no-ansi`, it prints Composer's text.

## Options

| Option | Effect |
| --- | --- |
| `--by-package` | Group by the package that suggests. This is the default. |
| `--by-suggestion` | Group by the suggested package. With `--by-package`, print both. |
| `-a`, `--all` | Include the suggestions of indirect dependencies. |
| `--list` | Print only the suggested names. |
| `--no-dev` | Leave out what `require-dev` packages suggest. |
