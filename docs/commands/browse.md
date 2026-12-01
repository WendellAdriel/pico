# browse

```shell
pico browse vendor/package
pico browse --homepage vendor/package
```

`pico browse` opens a package's repository in your browser. Without a name it opens the root package's. `pico home` is the same command.

The URL is the package's `support.source`, then its source URL, then its homepage. A package that is not installed is looked up in your repositories.

| Option | Effect |
| --- | --- |
| `-H`, `--homepage` | Open the package's homepage instead. |
| `-s`, `--show` | Print the URL instead of opening it. |

A package without a valid URL gets a warning, and the command exits with code 1 after the others open.
