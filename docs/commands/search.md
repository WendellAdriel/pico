# search

```shell
pico search http client
```

`pico search` finds packages in your repositories, the installed packages and the platform whose name, keywords or description match every token. Outside a project it searches the repositories in your global configuration.

```text
  pico  search  http

  ╭─ Results ─────────────────────────────────────────────────────────────────╮
  │ acme/meta                   Meta package for the http stack               │
  │ acme/http                   An HTTP client                                │
  │ acme/http-cache  abandoned  Caches <b>HTTP</b> responses                  │
  │ acme/legacy      abandoned  An old http layer                             │
  │ acme/verbose                A package whose description about http goes … │
  │ other/tool                  A command line tool                           │
  ╰───────────────────────────────────────────────────────────────────────────╯

  6 packages match http
```

Abandoned packages are marked. Piped, or with `--no-ansi`, it prints Composer's two columns.

## Options

| Option | Effect |
| --- | --- |
| `-N`, `--only-name` | Match only package names. |
| `-O`, `--only-vendor` | Match vendor names and print each vendor once. |
| `-t`, `--type=TYPE` | Only packages of this type, such as `library` or `project`. |
| `-f`, `--format=json` | Print the results as JSON. |
