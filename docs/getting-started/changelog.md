# Changelog

Here's an overview of the features in each release of Pico. The [GitHub releases](https://github.com/WendellAdriel/pico/releases) have the binaries and checksums.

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
