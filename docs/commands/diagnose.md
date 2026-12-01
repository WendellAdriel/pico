# diagnose

```shell
pico diagnose
```

`pico diagnose` checks the things that most often break an install: your project files, the PHP that runs scripts and plugins, git, the network, your repositories, proxies, GitHub access and free disk space.

```text
  pico  diagnose

  ╭─ Runtime ─────────────────────────────────────────────────────────────────╮
  │ ·  Pico                         dev                                       │
  │ ·  PHP version                  8.5.12                                    │
  │ ✓  PHP for scripts and plugins  PHP 8.5.12 at /usr/bin/php                │
  │ ·  Plugins                      none                                      │
  ╰───────────────────────────────────────────────────────────────────────────╯

  ╭─ Project ─────────────────────────────────────────────────────────────────╮
  │ !  composer.json                • No license specified, it is recommended │
  │                                   to do so. For closed-source software    │
  │                                   you may use "proprietary" as license.   │
  │                                 • require.acme/lib : exact version        │
  │                                   constraints (1.0.0) should be avoided   │
  │                                   if the package follows semantic         │
  │                                   versioning                              │
  │ ✓  Platform settings                                                      │
  ╰───────────────────────────────────────────────────────────────────────────╯

  ╭─ Git and network ─────────────────────────────────────────────────────────╮
  │ ✓  Git                          git version 2.43.0                        │
  │ -  packagist.org over http      Skipped: COMPOSER_DISABLE_NETWORK is set  │
  │ -  packagist.org over https     Skipped: COMPOSER_DISABLE_NETWORK is set  │
  │ -  github.com rate limit        Skipped: COMPOSER_DISABLE_NETWORK is set  │
  ╰───────────────────────────────────────────────────────────────────────────╯

  ╭─ Storage ─────────────────────────────────────────────────────────────────╮
  │ ✓  Disk space                                                             │
  │ ✓  Store                        ~/.local/share/pico/store, 120.4 GiB free │
  ╰───────────────────────────────────────────────────────────────────────────╯

  5 checks passed  ·  1 warning
```

It checks `composer.lock` only when the project has one, so a project with only `pico.lock` gets no lock row. It exits with code 1 after a warning and 2 after a failure. Piped, or with `--no-ansi`, it prints Composer's `Checking ...: OK` lines.

The checks follow Composer's, with these changes:

- Pico's version is compared with the latest Pico release on GitHub.
- The platform check runs against the PHP that runs scripts and plugins, with Xdebug off as the plugin host runs it.
- Two checks are added: the PHP for scripts and plugins, and the store directory, which must be writable and have free space.
- There are no signing key checks, no audit of Composer's own dependencies, and no OpenSSL, curl or zip version lines.

`COMPOSER_DISABLE_NETWORK=1` skips the network checks.
