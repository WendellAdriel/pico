# patch and patch-commit

```shell
pico patch vendor/package
pico patch-commit vendor/.pico/patch/vendor/package
```

Pico applies the patches that [cweagans/composer-patches](https://github.com/cweagans/composer-patches) 2 reads, and it does the work itself instead of running the plugin. `pico patch` and `pico patch-commit` make new patches in the same format, so a teammate who runs Composer with the plugin gets the same files.

## Where patches come from

Pico reads the plugin's three sources, in this order:

- `extra.patches` in `composer.json`
- the patches file, `patches.json` unless `extra.composer-patches.patches-file` names another
- `extra.patches` of the packages in `composer.lock`

```json
{
    "extra": {
        "patches": {
            "acme/lib": {
                "Fix the date parser": "patches/acme-lib-dates.patch"
            }
        }
    }
}
```

A patch can be a file in the project or a URL. The plugin's expanded format also works: a list of objects with `description`, `url` and optionally `sha256`, `depth` and `extra`. The other `extra.composer-patches` settings work as the plugin documents them, and so do their `COMPOSER_PATCHES_*` environment variables.

## When patches are applied

`install`, `update` and `reinstall` apply each package's patches before its files move into `vendor/`:

```text
  - Installing acme/lib (1.4.0): Extracting archive
  - Patching acme/lib
```

They patch when the project installs composer-patches, defines patches in `composer.json`, or has a patches file. With `--no-plugins` nothing is patched, as with Composer.

The first run writes `patches.lock.json` next to `composer.json`, in the plugin's format. Commit it with your patches. Later runs check it against the definitions and the patch files. When you edit a patch or change a definition, Pico rewrites `patches.lock.json` and patches only the packages whose patches changed. With the plugin you would run `composer patches-relock` and `composer patches-repatch` for that.

Patched packages always get their own copy of every file, even when the store links files into projects. A patch never changes the store or another project that uses the same package.

If a patch doesn't apply, the command stops and names the patch and the package. The package isn't moved into `vendor/`, so the version installed before stays as it was.

## Making a patch

`pico patch` copies an installed package, with the patches it already has, into a folder you can edit:

```shell
pico patch acme/lib
```

```text
  pico  patch  acme/lib

  ✓ Copied acme/lib to vendor/.pico/patch/acme/lib

  ╭─ i Edit, then save the patch ────────────────────╮
  │ Change the files in vendor/.pico/patch/acme/lib. │
  │                                                  │
  │ Try                                              │
  │ › pico patch-commit vendor/.pico/patch/acme/lib  │
  ╰──────────────────────────────────────────────────╯
```

Change the files there, then run `pico patch-commit` with that folder:

```shell
pico patch-commit vendor/.pico/patch/acme/lib --description "Fix the date parser"
```

It writes your changes to `patches/acme-lib.patch`, or `acme-lib-2.patch` and so on when that file exists, adds the patch to the patches file, and reinstalls the package with it. The edit folder is deleted. Without `--description`, the patch is described as "Changes made with pico patch".

## Differences from the plugin

- Patches apply with `git apply`, as the plugin's git patchers do. The FreeformPatcher, which runs a command a patch names, isn't supported.
- Path packages aren't patched, because their files are your own folder.
- The plugin's `patches-relock`, `patches-repatch` and `patches-doctor` commands aren't available. Pico keeps `patches.lock.json` and the patched packages up to date by itself.
- composer-patches 1.x reads another configuration. Pico runs it as a plugin, and it applies its patches itself.
- Pico applies patches even when the plugin isn't installed. Composer without the plugin installs the packages unpatched.
