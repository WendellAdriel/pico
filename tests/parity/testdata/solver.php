<?php

// Solves each generated case with the pinned Composer and prints one JSON result per case.
// Usage: php solver.php <composer.phar> <cases.json>

require 'phar://'.$argv[1].'/vendor/autoload.php';

use Composer\DependencyResolver\DefaultPolicy;
use Composer\DependencyResolver\PoolOptimizer;
use Composer\DependencyResolver\Request;
use Composer\DependencyResolver\Solver;
use Composer\DependencyResolver\SolverProblemsException;
use Composer\IO\NullIO;
use Composer\Package\Link;
use Composer\Package\Package;
use Composer\Package\Version\VersionParser;
use Composer\Repository\ArrayRepository;
use Composer\Repository\LockArrayRepository;
use Composer\Repository\RepositorySet;

$parser = new VersionParser();
$makePackage = static function (array $spec) use ($parser): Package {
    $package = new Package($spec['name'], $parser->normalize($spec['version']), $spec['version']);
    $links = [];
    foreach ($spec['links'] ?? [] as $type => $targets) {
        foreach ($targets as $target => $constraint) {
            $links[$type][$target] = new Link($spec['name'], $target, $parser->parseConstraints($constraint), $type, $constraint);
        }
    }
    $package->setRequires($links[Link::TYPE_REQUIRE] ?? []);
    $package->setConflicts($links[Link::TYPE_CONFLICT] ?? []);
    $package->setReplaces($links[Link::TYPE_REPLACE] ?? []);
    $package->setProvides($links[Link::TYPE_PROVIDE] ?? []);

    return $package;
};

$results = [];
foreach (json_decode(file_get_contents($argv[2]), true) as $case) {
    $repo = new ArrayRepository();
    foreach ($case['packages'] as $spec) {
        $repo->addPackage($makePackage($spec));
    }
    $locked = new LockArrayRepository();
    $request = new Request($locked);
    foreach ($case['locked'] ?? [] as $spec) {
        $package = $makePackage($spec);
        $locked->addPackage($package);
        if ($spec['fix'] ?? false) {
            $request->fixPackage($package);
        } elseif ($spec['lock'] ?? false) {
            $request->lockPackage($package);
        }
    }
    foreach ($case['requires'] as $name => $constraint) {
        $request->requireName($name, $parser->parseConstraints($constraint));
    }

    $set = new RepositorySet($case['minimumStability']);
    $set->addRepository($repo);
    $set->addRepository($locked);
    $policy = new DefaultPolicy($case['preferStable'], $case['preferLowest']);
    $optimizer = $case['optimize'] ? new PoolOptimizer($policy) : null;

    try {
        $pool = $set->createPool($request, new NullIO(), null, $optimizer);
        $solver = new Solver($policy, $pool, new NullIO());
        $operations = [];
        foreach ($solver->solve($request)->getOperations() as $operation) {
            $operations[] = $operation->show(false);
        }
        $results[] = ['operations' => $operations];
    } catch (SolverProblemsException $e) {
        $results[] = ['problems' => $e->getPrettyString($set, $request, $pool, false)];
    } catch (\Throwable $e) {
        $results[] = ['error' => $e->getMessage()];
    }
}

echo json_encode($results, JSON_UNESCAPED_SLASHES | JSON_UNESCAPED_UNICODE);
