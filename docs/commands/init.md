# init

```shell
pico init
```

`pico init` writes `pico.yaml`, the YAML manifest that [Project files](/files) describes. In a project with a `composer.json`, it converts that file. In a folder without one, it starts a new project.

## Convert a project

Run `pico init` in the project's folder:

```text
  ╭─ ✓ Converted composer.json into pico.yaml ───────────────────────────────╮
  │ composer.json is now generated from pico.yaml. Edit pico.yaml and commit │
  │ both.                                                                    │
  │ Moved the credentials for nova.laravel.com into pico.auth.yaml, which    │
  │ .gitignore lists.                                                        │
  ╰──────────────────────────────────────────────────────────────────────────╯
```

Pico writes `pico.yaml` with the same data as `composer.json`, then writes `composer.json` again in the form it generates. Only the key order changes, so the content hash in `composer.lock` stays the same. It also creates `pico.config.yaml` when the project has none.

Credentials written in `composer.json`, such as `config.http-basic`, move to `pico.auth.yaml`, and so does the project's `auth.json`. Pico adds `pico.auth.yaml` to `.gitignore`, creating the file if needed, and never prints the secrets. Once `pico.auth.yaml` looks right, delete `auth.json`: Pico ignores it from then on.

`pico init` refuses when `pico.yaml` already exists. To convert `composer.json` into `pico.yaml` again, for example after `composer.json` was edited by hand, pass `--force`. It replaces `pico.yaml`, so any change you made there since is lost.

## Start a new project

```shell
pico init --name acme/app --require laravel/framework:^13.0 --autoload src/
```

In a folder without `composer.json`, `pico init` builds the project from the options, and writes `pico.yaml` and `composer.json`. With `-n` it uses the options and their defaults. Otherwise it asks for each value, with the option as the default:

| Option | Effect |
| --- | --- |
| `--name` | The package name, `vendor/name`. It defaults to your user name and the folder's name. |
| `--description` | The description. |
| `--author` | The author, as `Name <email>`. It defaults to your git `user.name` and `user.email`. |
| `--type` | The package type, such as `project` or `library`. |
| `--homepage` | The homepage. |
| `--require`, `--require-dev` | Packages with constraints, such as `acme/lib:^1.0`. Each needs a constraint. |
| `--stability`, `-s` | The minimum stability. |
| `--license`, `-l` | The license. |
| `--repository` | A repository, as a URL or JSON. |
| `--autoload`, `-a` | A PSR-4 folder for the package's namespace, such as `src/`. Pico creates the folder. |

The options only apply to a new project, so `pico init` refuses them when `composer.json` exists.

With `--autoload` and no dependencies, Pico writes the autoloader as `pico dump-autoload` does.

## Questions

Without `-n`, a color terminal first plays the Pico banner; press any key to skip to its last frame. Then `pico init` asks for the package name, description, author, minimum stability, type and license, then offers to search for dependencies and dev dependencies, and asks for the autoload folder. A color terminal searches as you type, as [`pico require`](/commands/require#searching-for-packages) does:

```text
  pico  init  pico.yaml

  ✓ Package name  acme/app
  ✓ Description  Billing service
  ✓ Author  Jane Doe <jane@example.com>
  ✓ Minimum stability  stable
  ✓ Package type  project
  ✓ License  MIT

  ? Add dependencies now?
    Search for packages to require. You can add more later with pico require.

    › Yes  search and pick packages
      No   start with no dependencies
```

Pico then shows the `pico.yaml` it is about to write and asks before writing it. Inside a Git repository, it offers to add `vendor/` to `.gitignore` and, for a library, to mark `composer.lock` `export-ignore` in `.gitattributes`. With dependencies, it offers to install them, as `pico update` does.

Piped, Pico asks Composer's questions in Composer's order, so a script that answers `composer init` answers `pico init` too.

## Terminal output

With `-n` in a terminal, Pico shows the `pico.yaml` it wrote and what to run next:

```text
  pico  init  pico.yaml

  ╭─ pico.yaml ────────────────────────────╮
  │ name: acme/app                         │
  │ authors: [Jane Doe <jane@example.com>] │
  │                                        │
  │ dependencies: {}                       │
  ╰────────────────────────────────────────╯

  ╭─ ✓ Created pico.yaml ─────────╮
  │ Try                           │
  │ › pico require vendor/package │
  │ › pico install                │
  ╰───────────────────────────────╯
```

Piped, or with `--no-ansi`, it prints `Writing ./pico.yaml` as Composer does.
