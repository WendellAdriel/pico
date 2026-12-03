# clear-cache

```shell
pico clear-cache
```

`pico clear-cache` empties Composer's caches: repository metadata (`cache-repo-dir`), downloaded archives (`cache-files-dir`), VCS mirrors (`cache-vcs-dir`), then whatever else is in `cache-dir`. Its aliases are `clearcache` and `cc`.

```text
  pico  clear-cache  ~/.cache/composer

  ╭─ Caches ─────────────────────────────────────╮
  │ ✓  vcs    878.9 KiB  ~/.cache/composer/vcs   │
  │ ✓  repo   390.6 KiB  ~/.cache/composer/repo  │
  │ ✓  files  2.9 MiB    ~/.cache/composer/files │
  │ ✓  other  13 B       ~/.cache/composer       │
  ╰──────────────────────────────────────────────╯

  ✓ 4 caches cleared  ·  4.1 MiB freed

  ╭─ i The package store was kept ────────────────────────────────────────╮
  │ Pico's store in ~/.local/share/pico/store is separate from Composer's │
  │ caches. Installs keep using it.                                       │
  ╰───────────────────────────────────────────────────────────────────────╯
```

A cache that doesn't exist yet shows as `not created`, and one set to a null device such as `/dev/null` shows as `disabled`. Piped, or with `--no-ansi`, Pico prints Composer's `Clearing cache (…)` lines.

Pico's package store is not a cache, so `clear-cache` never touches it. Installs take package files from the store instead of unpacking archives again.

## Garbage collection

```shell
pico clear-cache --gc
```

With `--gc`, Pico only removes what Composer's garbage collection would:

| Cache | Removed |
|---|---|
| `files` | Archives older than `cache-files-ttl`, then the least recently used ones until the cache fits `cache-files-maxsize`. |
| `repo` | Metadata older than `cache-ttl`. |
| `vcs` | Mirrors not updated within `cache-ttl`. |

The rest of `cache-dir` is left alone. On a terminal, each row of the Caches panel says what was removed from that cache, such as `entries older than 6 months`.
