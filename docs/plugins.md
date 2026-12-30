# Plugins

Pico runs Composer plugins as Composer 2.11.4 does: the same `allow-plugins` rules decide which ones run, they hear the same events in the same order, and their commands and installers work. Pico does the resolving, downloading and file work in Go, and runs each plugin's PHP code in a separate PHP process, the plugin host.

::: warning
A plugin runs its own code with your user's permissions during every command that loads it. Allow only plugins you trust, and pass `--no-plugins` in a project you don't trust.
:::

## Which plugins run

A plugin runs when `allow-plugins` allows it, in `composer.json` or `pico.yaml`, or in the global config for a global plugin, one that `COMPOSER_HOME/composer.json` requires:

```json
{
    "config": {
        "allow-plugins": {
            "php-http/discovery": true,
            "symfony/*": true,
            "pestphp/pest-plugin": false
        }
    }
}
```

When `allow-plugins` doesn't list a plugin, Pico asks in a terminal whether to trust it. Pick an answer with the arrow keys and Enter, or press its key: `y` and `n` write the answer to `allow-plugins`, and `d` skips the plugin for this run without changing `composer.json`. The list starts on `d`. Without a terminal, a plugin that isn't listed stops the command with an error that names it. `--no-plugins` installs every plugin as a plain package and runs none of them.

Pico starts the plugin host only for a command that loads an allowed plugin, so projects without plugins never start PHP for them. The host needs PHP: Pico uses `PHP_BINARY` when it names a PHP binary, and otherwise `php` from `PATH`. It loads Composer's own classes, which Pico unpacks into its [package store](/store) the first time a project needs them.

cweagans/composer-patches 2 is the exception: Pico applies its patches itself and doesn't run it. See [patch](/commands/patch).

## What plugins can do

- **Listen to events.** Plugins hear `init`, `command`, `pre-command-run`, the install and update events, the package events, `pre-pool-create`, `pre-file-download` and `post-file-download`, in Composer's priority order, together with the project's [scripts](/scripts). `install`, `update`, `require`, `remove`, `reinstall`, `dump-autoload`, `show` and `validate` load plugins and fire `command`.
- **Add commands.** Plugin commands appear in `pico list`, with their aliases, and run in the plugin host. `pico help` describes their arguments, options and help text. A global plugin's commands work in any folder, inside a project or outside one.
- **Add installers.** An installer from a plugin, such as composer/installers, takes the package types it supports. The install, update or removal runs in PHP, and Pico places the files and binaries where the installer asks.
- **Change the project.** Pico applies these changes before its next step: config settings, repositories added before or after the others, the root package's `repositories`, `require`, `require-dev`, `conflict`, `provide`, `replace`, `extra`, `autoload` and `autoload-dev`, installers added or removed, the `extra` of an installed package, and the input of the running command. A plugin that turns off the audit or the package suggestions turns them off in Pico too.
- **Run an install.** A plugin that creates or clones a `Composer\Installer` and runs it, as php-http/discovery and wikimedia/composer-merge-plugin do, gets a new install of the project with the settings it gave, including temporary constraints, an additional fixed repository, package types, audit settings, its own `Config`, and `disablePlugins()`. Its policy can be the one the config sets, as is or with blocking or cooldown blocking turned off; any other stops the command, as [Differences](/differences) lists.
- **Read the project.** The `Composer` object a plugin receives holds what Pico loaded: the config and auth, the root package and its version, the repositories, the installed packages and the lock. In a project with only pico.lock, the lock reads as the composer.lock Pico would write.
- **Create Composer objects.** A plugin that calls `Composer\Factory::create`, as symfony/flex and php-http/discovery do, gets an object Pico loads fresh from the files, without a Composer install. Its plugins and events run through Pico, as the project's own do.

Any other change stops the command with an error that names the plugin, such as replacing the event dispatcher or a built-in installer, removing a setting, or changing the root package's name or version. Pico can't apply such a change, and going on without it would install something different from Composer.

PHP errors in plugins and [script callbacks](/scripts) work as in Composer: a PHP warning or notice stops the command, and only the first deprecation notice is shown unless you pass `-v`.

## Tested plugins

Each of these plugins runs through `require`, `install`, `update` and `remove` with the same files and output as Composer, on PHP 8.5, 8.1 and 7.2, at the version each PHP resolves. laravel/vet needs PHP 8.4, and pestphp/pest-plugin has no release for PHP 7.2, so there both tools refuse them the same way.

- symfony/flex
- pestphp/pest-plugin, and pestphp/pest itself, whose `vendor/pest-plugins.json` lists Pest's plugins in Composer's order and whose `pico exec pest` prints what `composer exec pest` prints
- php-http/discovery
- composer/installers
- cweagans/composer-patches 2, which Pico applies itself, and 1.x, which runs as a plugin
- phpstan/extension-installer
- symfony/runtime
- laravel/vet
- wikimedia/composer-merge-plugin

The remaining differences are listed in [Differences](/differences#plugins).
