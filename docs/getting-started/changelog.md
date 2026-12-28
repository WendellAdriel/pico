# Changelog

Here's an overview of the features in each release of Pico. The [GitHub releases](https://github.com/WendellAdriel/pico/releases) have the binaries and checksums.

## 0.2.2

* Fixes the `Function spl_object_hash() is deprecated` notices that Pico printed on PHP 8.6 in projects with Composer plugins.
* Handles PHP errors in plugins and script callbacks as Composer does, on every PHP version. A PHP warning or notice now stops the command instead of only being printed, so a plugin that raises one fails in Pico as it fails in Composer.
* Shows the first deprecation notice a plugin or callback raises, whatever your php.ini reports, and the rest with `-v`.
* Fixes commands that failed with `bridge host exited` when a script or another step kept Pico from calling a plugin for more than 60 seconds.
* Ends with the exit code of a plugin's PHP process when it fails, as Composer does. A PHP warning in a plugin's shutdown function gives 255, where Pico returned 0.
* Lets a plugin's shutdown functions and destructors read the lock file and config, run scripts and start installs. They failed with `Pico closed the connection during a call`.
* Ends with the code of an exception a plugin throws, where Pico always returned 1. A script the plugin runs that fails gives the script's code, and a download error gives 100, in script callbacks too.

## 0.2.1

* Fixes updating or removing a Composer plugin, which could stop `pico update` and `pico remove` with `json: cannot unmarshal object into Go struct field pluginState.plugins` ([#22](https://github.com/WendellAdriel/pico/issues/22)).
* Accepts lists with gaps in their keys from plugins, as Composer does, for command aliases and usages, package types, ignored platform requirements and root package aliases.

## 0.2.0

* Adds a built-in PHP version manager for Linux and macOS. See [Choosing PHP](/php).
* Installs prebuilt StaticPHP builds side by side with `pico php install`, and checks the checksum of every download. The `common` set of extensions is the default; `--set` picks another.
* Lists, inspects and removes builds with `pico php list`, `pico php info` and `pico php uninstall`. Uninstall refuses the build a project or the global choice still uses.
* Reads and changes one php.ini shared by every build with `pico php ini`. `--all` lists every value PHP uses, and Pico asks PHP to check a new value before it saves it.
* Sets the global PHP with `pico php use`, and pins a project's PHP with `pico php pin`, which writes `php` and `php-set` to `pico.config.yaml`. Pico also reads `.php-version` files.
* Runs scripts and plugins with the PHP the project pins, offers to download a pinned build that is missing, and stops when the pin falls outside `require.php` unless you pass `--ignore-platform-reqs`.
* Adds a `php` command in `~/.pico/bin` that runs the PHP the current folder chooses. `install.sh` creates it and prints the line that adds it to your PATH.
* Names the extension set that has a missing extension, and shows in `pico diagnose` which PHP runs and what chose it.
* Keeps the system PHP on Intel Macs unless a project names a set.

## 0.1.0

* Initial release of Pico, a package manager for PHP applications that is compatible with Composer 2.11.4.
* Runs every Composer command, alias, argument and option, and reads and writes `composer.json`, `composer.lock`, `vendor/` and the autoloader as Composer does.
* Runs your scripts at Composer's lifecycle points, and loads Composer plugins once `allow-plugins` allows them.
* Installs from Packagist, Composer repositories, Git, Mercurial, Subversion, Fossil and Perforce, path repositories and archives.
* Keeps one copy of each package in a [store](/store) shared by all your projects, and installs offline from it.
* Runs installs, updates and scripts across the projects of a monorepo with [workspaces](/workspaces).
* Adds `pico.yaml`, `pico.lock` and `pico.config.yaml` as shorter YAML [project files](/files), next to Composer's.
* Applies the patches cweagans/composer-patches reads, and makes new ones with `pico patch`.
* Draws its own terminal layout in a color terminal, and prints Composer's lines when piped or with `--no-ansi`.
* Updates itself with `pico self-update`, from the GitHub releases.
* Runs a no-op install in 70 ms where Composer takes 1,035 ms on Laravel. See [Performance](/performance).
* Includes two security fixes that Composer made after 2.11.4: a redirect to another origin keeps only the headers on Composer's allowlist, and an advisory's upper bound such as `<2.0.0` also covers 2.0.0's pre-releases. See [Differences](/differences).
* Publishes build provenance and SBOM attestations for every binary, which you may check with `gh attestation verify`. See [Verify a release](/getting-started/installation#verify-a-release).
* Runs on Linux and macOS, on amd64 and arm64.
