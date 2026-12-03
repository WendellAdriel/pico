# repository

```shell
pico repository list
```

`pico repository` lists and edits the repositories in your project's manifest. Its alias is `repo`. With no action it lists them.

```text
  pico  repo  composer.json · 3 repositories

  ╭─ Repositories ───────────────────────────────────────╮
  │ acme           vcs       https://github.com/acme/foo │
  │ private        composer  https://repo.example.org    │
  │ packagist.org  composer  https://repo.packagist.org  │
  ╰──────────────────────────────────────────────────────╯

  3 repositories

  ╭─ i Add a repository ─────────────╮
  │ Try                              │
  │ › pico repo add <name> vcs <url> │
  ╰──────────────────────────────────╯
```

The list includes the repositories from your global config. A repository without a URL, such as a `package` repository, shows its JSON instead.

## Actions

| Action | What it does |
|---|---|
| `list` (`ls`, `show`) | Lists the repositories. |
| `add <name> <type> <url>` | Adds a repository. Pass the repository as JSON instead of a type and URL for other settings. |
| `remove <name>` (`rm`, `delete`) | Removes a repository. Removing `packagist.org` disables it. |
| `set-url <name> <url>` | Changes a repository's URL. |
| `get-url <name>` | Prints a repository's URL and nothing else, so scripts can read it. |
| `disable packagist.org` | Stops Pico from looking packages up on packagist.org. |
| `enable packagist.org` | Looks packages up on packagist.org again. |

```shell
pico repo add acme vcs https://github.com/acme/foo
pico repo add zips '{"type": "artifact", "url": "dist"}'
```

## Where a repository goes

Pico searches repositories from top to bottom, so order decides which repository wins when two have the same package. `add` puts a new repository first. Use one of these options to place it elsewhere:

| Option | Places the repository |
|---|---|
| `--append` | Last. |
| `--before <name>` | Right before the repository named. |
| `--after <name>` | Right after the repository named. |

```text
  pico  repo  add · composer.json

  ╭─ Repositories ────────────────────────────────────╮
  │ +  baz      vcs       https://example.org/baz     │
  │    acme     vcs       https://github.com/acme/foo │
  │    private  composer  https://repo.example.org    │
  ╰───────────────────────────────────────────────────╯

  ╭─ ✓ Added repository baz before acme ─────╮
  │ Repositories are searched top to bottom. │
  │                                          │
  │ Try                                      │
  │ › pico update                            │
  ╰──────────────────────────────────────────╯
```

The edits print nothing when piped, or with `--no-ansi`. In a `pico.yaml` project, Pico carries the change into `pico.yaml`.

## Other files

`--global` (`-g`) edits your global `config.json` instead of the project, and `--file <path>` edits the file you name.
