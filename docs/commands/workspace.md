# workspace

```shell
pico workspace [options] <command> [arguments]
pico ws [options] <command> [arguments]
```

`pico workspace`, or `pico ws`, works on the projects of a [workspace](/workspaces). Composer has no such command.

| Command | What it does |
| --- | --- |
| `list` | Lists the members, their paths and the members each one uses. |
| `validate` | Checks the workspace, then runs `pico validate` in each member. |
| `install`, `update`, `audit`, `dump-autoload`, `run-script` | Runs the command in each member, in dependency order. |

The workspace's options go before the command. Everything after the command goes to each member as it is, so `pico ws install --no-dev` runs `pico install --no-dev` in each member, and `pico ws --plan install --no-dev` shows what that would run.

| Option | Effect |
| --- | --- |
| `--filter <filter>` | Works on some members only. Repeat it to add more. `list` ignores it and always lists every member. |
| `--jobs <n>` | How many members run at once. The default is 4, or fewer on a machine with fewer CPUs. |
| `--keep-going` | Keeps starting members after one fails. Only the members that use a failed member are skipped. |
| `--plan` | Prints the members in run order with the command each one gets, and runs nothing. |
| `--format json` | With `list`, prints JSON. |

## Filters

| Filter | Selects |
| --- | --- |
| `acme/api`, `acme/*` | members by name |
| `./apps/api`, `../apps/*` | members by path, from the current folder |
| `acme/api...` | the member and the members it uses, and the ones those use |
| `...acme/lib` | the member and the members that use it, and the ones that use those |
| `!acme/legacy` | leaves members out |

Without a filter, every member is selected, wherever you run the command. A filter that matches no member is an error.

## Run order

A member runs after the members it uses. Members that don't depend on each other run in path order. Members that use each other in a circle run one after another in path order, and `validate` warns about the circle.

## Running a command

```shell
pico ws install
```

Each member runs its own `pico <command>` in its own folder, with no input. It takes its own project lock, so a member never waits for another, and members share only the store and the download cache. Up to `--jobs` members run at once.

When a member fails, no new member starts. The members already running finish, and the others are skipped. With `--keep-going`, every member whose local dependencies succeeded still runs.

Pico exits with the exit code of the first member that failed, in run order, or 0 when all succeeded. On a terminal, Ctrl-C stops the running members, starts no new ones and exits with 130.

On a color terminal, each member gets a row that shows whether it is waiting, running or done, with what it did and how long it took. When the run ends, the output of each failed member follows under its path:

```text
  pico  ws install  4 members · 4 jobs

  ✓ packages/util  acme/util   Up to date  28 ms
  ✓ packages/lib   acme/lib    1 installed  14 ms
  ✗ apps/admin     acme/admin  exit 2  12 ms
  ✓ apps/api       acme/api    2 installed  15 ms

  ── apps/admin ──

  pico  install  pico.lock
  ...

  3 succeeded  ·  1 failed  ·  59 ms
```

With `-v`, the output of every member follows.

Piped or with `--no-ansi`, each member's output is printed as the command prints it on its own. Lines on stderr mark where each member starts and ends, and the last line counts the results. The members' output is printed in run order, even when they run at once:

```text
> packages/lib (acme/lib): pico install
Installing dependencies from lock file (including require-dev)
...
< packages/lib: exit 0, 1.2 s
> apps/api (acme/api): pico install
...
< apps/api: exit 2, 340 ms
- apps/admin (acme/admin): skipped
Workspace install: 1 succeeded, 1 failed, 1 skipped in 1.6 s
```

## list

```text
  pico  ws list  ~/code/shop · 4 members

  ╭─ Members · 4 ───────────────────────────╮
  │ acme/shop   .             uses acme/lib │
  │ acme/admin  apps/admin    uses acme/lib │
  │ acme/api    apps/api      uses acme/lib │
  │ acme/lib    packages/lib                │
  ╰─────────────────────────────────────────╯

  4 members  ·  3 local dependencies
```

Piped, or with `--no-ansi`, it prints one line per member: its name, its path and the members it uses, separated by commas:

```text
acme/shop . acme/lib
acme/admin apps/admin acme/lib
acme/api apps/api acme/lib
acme/lib packages/lib
```

`--format json` prints the root and, for each member, `name`, `path` and `dependencies`.

## validate

```text
  pico  ws validate  ~/code/shop · 4 members

  ╭─ Warnings · 1 ────────────────────────────────────────────────────────────╮
  │ !  apps/admin requires acme/lib ^1.2, which packages/lib (dev-main) does  │
  │    not satisfy.                                                           │
  ╰───────────────────────────────────────────────────────────────────────────╯

  4 members checked  ·  1 warning
```

Errors make it exit with 1, and any other command stops on them:

- two members with the same name
- a `workspace` entry with `..` or an absolute path
- a member manifest Pico can't read

Warnings leave the exit code at 0:

- a `workspace` entry that matches nothing
- a member that requires another member's name with no path repository to it
- a constraint that the local member's version doesn't satisfy
- a path repository that reaches a folder that isn't a member
- members that use each other in a circle

Piped, it prints one `Error:` or `Warning:` line per finding, then the counts.

## --plan

```shell
pico ws --filter acme/api... --plan install --no-dev
```

```text
  pico  ws install  --plan · 2 of 4 members · 4 jobs

  ╭─ Plan ───────────────────────────────────────────╮
  │ 1  packages/lib  acme/lib  pico install --no-dev │
  │ 2  apps/api      acme/api  pico install --no-dev │
  ╰──────────────────────────────────────────────────╯

  2 members  ·  nothing ran
```

Piped, it prints one line per member:

```text
1 packages/lib acme/lib: pico install --no-dev
2 apps/api acme/api: pico install --no-dev
```
