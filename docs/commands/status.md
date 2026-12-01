# status

```shell
pico status
pico status -v
```

`pico status` checks the installed packages for local edits. It compares each package installed from a dist with a fresh copy from the store, checks each git checkout for changed files and unpushed commits, and reports a checkout that moved to another commit than the one installed.

```text
  pico  status

  ╭─ Changed files ─────────╮
  │ vendor/acme/lib  1 file │
  ╰─────────────────────────╯

  1 package changed

  ╭─ i See what changed ──────────────────────╮
  │ Try                                       │
  │ › pico status -v  lists the changed files │
  ╰───────────────────────────────────────────╯
```

`-v` lists the changed files under each package, and `-vv` adds the commits to version changes. `status` runs the `pre-status-cmd` and `post-status-cmd` scripts around the check.

The exit code adds up what it found: 1 for changed files, 2 for unpushed commits and 4 for a checkout on another commit. Piped, or with `--no-ansi`, `status` prints Composer's text.
