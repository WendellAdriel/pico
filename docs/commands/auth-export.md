# auth-export

```shell
pico auth-export
```

`pico auth-export` writes your project's `auth.json` from [`pico.auth.yaml`](/files#pico-auth-yaml), so Composer can authenticate in a `pico.yaml` project too. Pico itself keeps reading `pico.auth.yaml`.

```text
  pico  auth-export  pico.auth.yaml → auth.json

  ╭─ Credentials ──────────────────────────────────────────────────╮
  │ repo.example.org    http-basic    user deploy, password hidden │
  │ github.com          github-oauth  token hidden                 │
  │ gitlab.example.org  gitlab-token  token hidden                 │
  ╰────────────────────────────────────────────────────────────────╯

  ╭─ ✓ Wrote auth.json ─────────────────────────────────────────────────────────────────────────╮
  │ Composer can now authenticate in this project. auth.json is in .gitignore, and only you can │
  │ read it (mode 0600).                                                                        │
  │ Pico keeps reading pico.auth.yaml. Run this again after you change it.                      │
  ╰─────────────────────────────────────────────────────────────────────────────────────────────╯
```

The list shows user names and certificate paths, never a password, token or header. Piped, or with `--no-ansi`, Pico prints one line saying how many credentials it wrote.

Pico adds `auth.json` to `.gitignore`, as it does for `pico.auth.yaml`, and makes it readable by your user only.

## Keeping the two files in step

`auth.json` is a copy. Edit `pico.auth.yaml`, or use `pico config`, then run `pico auth-export` again. While the copy matches, Pico reads `pico.auth.yaml` without comment. Once they differ, Pico warns that it ignores `auth.json` and suggests running `pico auth-export`.

When `auth.json` holds credentials that `pico.auth.yaml` doesn't, `pico auth-export` stops without writing anything, so you don't lose them. Move them into `pico.auth.yaml` first, or delete `auth.json`.
