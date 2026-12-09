# create-project

```shell
pico create-project acme/skeleton my-app
```

`pico create-project` starts a new project from a package, such as a framework's skeleton. Pico fetches the package into a new folder, then installs its dependencies there. Without `-n`, a color terminal first plays the Pico banner; press any key to skip to its last frame.

```text
  pico  create-project  acme/skeleton → my-app

  ✓ Downloaded acme/skeleton 1.1.0
  › post-root-package-install echo root-package-installed >> trace.log

  ╭─ Lock file · 2 installs ──╮
  │ + acme/lib   1.1.0        │
  │ + acme/tool  1.0.0        │
  ╰───────────────────────────╯

  ✓ Lock file written
  ✓ Vendor folder updated
  ✓ Autoloader generated
  › post-create-project-cmd echo created >> trace.log

  2 installed  ·  2 downloaded  ·  52 ms

  ╭─ ✓ Created my-app ──────────────────────────────────────────────────────────────╮
  │ acme/skeleton 1.1.0 is ready in ~/code/my-app. It uses composer.json; pico init │
  │ converts it to pico.yaml.                                                       │
  │                                                                                 │
  │ Try                                                                             │
  │ › cd my-app                                                                     │
  │ › pico init                                                                     │
  ╰─────────────────────────────────────────────────────────────────────────────────╯
```

## The folder and the version

The second argument is the folder. Without it, Pico uses the package's name without its vendor, so `acme/skeleton` goes into `skeleton`. The folder must be new or empty; Pico changes nothing when it isn't. `--ask` asks for the folder instead.

Pico takes the latest stable version. Pick another one with a third argument or after the name:

```shell
pico create-project acme/skeleton my-app 2.0.0
pico create-project acme/skeleton:^2.0 my-app
```

`--stability` lets Pico pick a less stable version, such as `--stability=beta`. A version such as `2.0.0-beta1` or `^2.0@beta` sets the stability on its own.

Pico looks the package up in packagist.org and the repositories of your global config. `--repository` replaces them with the ones you name: a URL, a `.json` file, or a JSON object, as `pico init --repository` takes them. `--add-repository` also writes them into the new project's `composer.json`.

## The lock files

The new project keeps its `composer.json`. When the package ships a `composer.lock`, Pico installs from it, imports it into `pico.lock` and keeps `composer.lock` up to date from then on. Without one, Pico resolves the dependencies and writes `pico.lock` only, as for any new project. Run `pico init` in the project when you want to edit `pico.yaml` instead of `composer.json`.

`--require vendor/package:constraint` adds a package to the new `composer.json` before the install. A shipped `composer.lock` no longer matches then, so Pico resolves the dependencies again.

## Version control history

`--prefer-source` clones the package with Git instead of downloading it. The clone still points at the package's repository, so Pico asks whether to remove its `.git` folder. `--remove-vcs` removes it without asking, and `--keep-vcs` keeps it and implies `--prefer-source`. Without a terminal to ask on, Pico removes it.

Once the history is gone, Pico writes the package's version in place of any `self.version` constraint in `composer.json`.

## Scripts

The package's `post-root-package-install` script runs once it is in place, and `post-create-project-cmd` runs at the end, after the install. `--no-scripts` skips every script.

## Options

| Option | What it does |
|---|---|
| `--stability`, `-s` | The least stable version Pico may pick: `stable`, `RC`, `beta`, `alpha` or `dev`. Without it, the version decides, and `stable` without a version. |
| `--repository` | Looks the package up in this repository instead of the default ones. Repeat it for more. |
| `--add-repository` | Also adds the `--repository` entries to the new `composer.json`. |
| `--require` | Adds a package to the new `composer.json`, as `vendor/package:constraint`. Repeat it for more. |
| `--no-install` | Fetches the package and stops: the dependencies are not installed. |
| `--no-dev` | Leaves out the `require-dev` packages. |
| `--no-scripts` | Runs no scripts. |
| `--ask` | Asks for the folder. |
| `--prefer-source`, `--prefer-dist`, `--prefer-install` | How the package and its dependencies are fetched, as for `pico install`. |
| `--keep-vcs`, `--remove-vcs` | Keeps or removes the version control history of a package installed from source, without asking. |
| `--no-audit`, `--audit-format` | Skips the audit after the install, or sets its format. |
| `--no-blocking`, `--no-cooldown` | Turns off the policy blocking, or only the cooldown, as for `pico install`. |
| `--ignore-platform-req`, `--ignore-platform-reqs` | Ignores some or all platform requirements. |
| `--no-secure-http` | Allows plain HTTP while the package is fetched. |
| `--no-progress` | Prints no progress line. |

`--repository-url`, `--dev`, `--no-custom-installers` and `--no-security-blocking` are accepted for compatibility: use `--repository`, nothing, `--no-plugins` and `--no-blocking` instead.

Composer stops with an error when `--prefer-install` is given; Pico honors it.
