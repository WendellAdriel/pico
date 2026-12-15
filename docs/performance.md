# Performance

Pico is measured against Composer on the same machine, with the same workloads and the same package mirror. This page reports those measurements, including the scenarios where Pico is not faster or uses more memory. Your results depend on your project, your machine and your network, so treat the numbers as one measured case rather than a promise.

## How it was measured

- **Machine:** a Linux cloud VM with 4 vCPUs (Intel Xeon, 2.6 GHz), 8 GB of memory, ext4 and PHP 8.5.13, on 2026-12-14.
- **Tools:** Composer 2.11.4 and then Pico, in the same session, five runs each. The tables show the median.
- **Network:** both tools download from a local mirror of the packages each workload needs, so the network doesn't decide the result.
- **Workloads:**
  - Laravel: `laravel/laravel` 13.11, 110 packages.
  - Symfony: the skeleton with the webapp pack, 129 packages, using Symfony Flex.
  - A small library.
  - Two real applications, Monica and Mautic, pinned to a commit.
  - A generated project that stresses the resolver.
- **Variants:** each workload runs in the variants that apply to it: as it ships (with its scripts and plugins), with `--no-scripts`, and with `--no-plugins`. The "Pico-owned" rows run no scripts and no plugins, so all of their time is Pico's own work.
- **Memory:** the peak of Pico's memory plus the memory of every process it starts, such as PHP for scripts and plugins, all counted together.
- **Correctness:** every resolution, update and audit row locked the same packages, or reported the same advisories, with both tools.

## Pico's own work

Laravel with `--no-scripts`, and Symfony with `--no-plugins` for resolution:

| Scenario | Composer | Pico | Faster | Peak memory | Goal |
| --- | --- | --- | --- | --- | --- |
| No-op install | 1,035 ms | 70 ms | 14.8× | 70 → 36 MB (−49%) | 10× |
| Install from the cache, `vendor/` removed | 1,923 ms | 168 ms | 11.5× | 121 → 57 MB (−53%) | 10× |
| Install with empty caches | 1,920 ms | 700 ms | 2.7× | 121 → 82 MB (−32%) | 3× |
| Resolution without a lock, Laravel | 962 ms | 322 ms | 3.0× | 109 → 103 MB (−5%) | 5× |
| Resolution without a lock, Symfony | 1,088 ms | 423 ms | 2.6× | 117 → 101 MB (−14%) | 5× |
| `dump-autoload --optimize` | 1,038 ms | 59 ms | 17.5× | 68 → 38 MB (−45%) | 5× |
| Disk for 10 Laravel projects | 806 MB | 286 MB | −64% | | −50% |
| Audit | 152 ms | 54 ms | 2.8× | 47 → 25 MB (−47%) | |
| Install one more Laravel project, store shared | 1,814 ms | 295 ms | 6.2× | 120 → 77 MB (−36%) | |

The goals are the ones the project set for itself: at least that much faster, and memory at least 25% below Composer's. Pico reaches them for no-op installs, installs from the cache, `dump-autoload` and disk. It misses three:

- **Install with empty caches, 2.7× against 3×.** Both tools download the same archives in parallel. Pico also unpacks each one into its shared store and hashes every file, which is what makes later installs fast and lets projects share files.
- **Resolution, 2.6-3.0× against 5×.** Most of the time is reading and decoding the packages' metadata and solving, and both tools do the same work there. Pico locks exactly the same packages.
- **Resolution memory, 5-14% below Composer's against 25%.** Pico keeps every candidate version of every package in memory while it solves.

## With scripts and plugins

Laravel as it ships, whose scripts run `php artisan` after each install:

| Scenario | Composer | Pico | Faster | Peak memory |
| --- | --- | --- | --- | --- |
| No-op install | 1,474 ms | 508 ms | 2.9× | 121 → 95 MB (−21%) |
| Install from the cache | 2,056 ms | 615 ms | 3.3× | 125 → 102 MB (−18%) |
| Install with empty caches | 2,651 ms | 1,225 ms | 2.2× | 125 → 131 MB (+5%) |
| Resolution without a lock | 1,120 ms | 479 ms | 2.3× | 159 → 157 MB (−1%) |
| `dump-autoload --optimize` | 1,377 ms | 512 ms | 2.7× | 117 → 89 MB (−24%) |

The scripts themselves take the same time with both tools, so the ratios are lower than for Pico's own work.

## Where Pico is not faster

- **Prefetch** (downloading archives without installing them) takes 1.5 to 3.1 times as long as Composer's on every workload but the small library, such as 510 against 322 ms on Laravel. Composer only saves the archives. Pico also unpacks each one into its store and hashes its files, so the install that follows is fast.
- **Symfony with Flex** installs and resolves in about the time Composer takes (0.8-1.3×), and a resolution with Flex takes about a quarter longer. It uses up to 156% more memory, the most when it resolves. Flex is a plugin, so its PHP code runs in both tools and decides the time. While Flex works, Pico holds the package list twice: once in Pico and once in the PHP process that runs Flex.
- **Larger applications** can use more memory than with Composer. Monica uses 27-71% more when it installs with empty caches and 38-68% more when it resolves; Mautic with its plugins uses 51% more on a no-op install and 92% more on `dump-autoload`. Mautic's no-op install with plugins is only 1.1× faster.

## Limits and tuning

Pico bounds the work it runs at once, so a large project or a machine with many cores doesn't turn into unbounded memory or open files.

| What | Limit | Change it with |
| --- | --- | --- |
| HTTP requests at once | 50 (Composer uses 12) | `COMPOSER_MAX_PARALLEL_HTTP`, 1 to 50 |
| Packages unpacked at once | twice the CPUs, at least 12 and at most 16 | – |
| Archive entries written at once | 64 across all archives, and one per CPU within one archive | `GOMAXPROCS` for the second |
| `xz` and `rar` extraction tools at once | 10 | `COMPOSER_MAX_PARALLEL_PROCESSES`, 1 to 50 |
| Size of one unpacked archive | 4 GiB and 500,000 entries | – |
| Workspace members at once | 4, or fewer CPUs | `pico workspace --jobs` |
| Script and process time | 300 seconds | `process-timeout`, `COMPOSER_PROCESS_TIMEOUT` |
| A stalled download | 30 seconds without data | `COMPOSER_HTTP_STALL_TIMEOUT` |
| Progress redraws | 10 per second, only on a terminal | – |

Pico runs PHP only for the code that needs it: scripts written as PHP callbacks, and plugins. It starts that PHP process with the first such listener. When a command has no plugins and no PHP callback left to run, Pico stops the process before the remaining command-line scripts, such as `php artisan package:discover`, so the two don't hold memory at the same time.

Pico's garbage collector runs at a `GOGC` of 150, which favors time over memory. A `GOGC` environment variable replaces it. On a machine short of memory, `GOGC=75` lowers Pico's own peak by a tenth to a quarter on a large resolution, and makes resolutions and cold installs a tenth to a quarter slower.

## Reproduce the numbers

The benchmark harness lives in the repository. It builds a local package mirror from the pinned workloads, so the runs don't depend on Packagist's speed:

```bash
git clone https://github.com/WendellAdriel/pico && cd pico
go run ./benchmarks/cmd/bench -tool composer -out results
go run ./benchmarks/cmd/bench -tool pico -out results
go run ./benchmarks/cmd/bench -compare results/<composer report>.json,results/<pico report>.json
```

Each run writes a Markdown and a JSON report to `results/`. The last command checks that both tools resolved the same packages and reported the same audit results. Add `-workloads targets` to measure only Laravel and Symfony. The Composer suite needs PHP and downloads the pinned Composer release. Run both suites on the same machine, one after the other, and with nothing else busy.
