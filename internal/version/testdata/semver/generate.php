<?php

// Dumps every static data provider of composer/semver's PHPUnit tests to cases.json.
// Usage: php generate.php <composer/semver checkout> <commit>

$root = $argv[1];
$commit = $argv[2];

spl_autoload_register(function ($class) use ($root) {
    $prefix = 'Composer\\Semver\\';
    if (strpos($class, $prefix) === 0) {
        $file = $root.'/src/'.str_replace('\\', '/', substr($class, strlen($prefix))).'.php';
        if (is_file($file)) {
            require $file;
        }
    }
});

eval('namespace PHPUnit\Framework; abstract class TestCase {}');

function export($value)
{
    if (is_array($value)) {
        return array_map('export', $value);
    }
    if ($value instanceof Composer\Semver\Constraint\Bound) {
        return array('class' => 'Bound', 'version' => $value->getVersion(), 'inclusive' => $value->isInclusive());
    }
    if ($value instanceof Composer\Semver\Constraint\MultiConstraint) {
        return array('class' => 'MultiConstraint', 'conjunctive' => $value->isConjunctive(), 'constraints' => export($value->getConstraints()), 'string' => (string) $value);
    }
    if ($value instanceof Composer\Semver\Constraint\Constraint) {
        return array('class' => 'Constraint', 'operator' => $value->getOperator(), 'version' => $value->getVersion(), 'string' => (string) $value);
    }
    if ($value instanceof Composer\Semver\Constraint\ConstraintInterface) {
        return array('class' => (new ReflectionClass($value))->getShortName(), 'string' => (string) $value);
    }
    if (is_object($value)) {
        throw new RuntimeException('Cannot export '.get_class($value));
    }

    return $value;
}

$files = new RecursiveIteratorIterator(new RecursiveDirectoryIterator($root.'/tests', FilesystemIterator::SKIP_DOTS));
$paths = array();
foreach ($files as $file) {
    if (substr($file->getFilename(), -8) === 'Test.php') {
        $paths[] = $file->getPathname();
    }
}
sort($paths);

$providers = array();
foreach ($paths as $path) {
    require_once $path;
    $relative = substr($path, strlen($root.'/tests/'), -4);
    $class = new ReflectionClass('Composer\\Semver\\'.str_replace('/', '\\', $relative));
    foreach ($class->getMethods(ReflectionMethod::IS_STATIC) as $method) {
        if ($method->getDeclaringClass()->getName() !== $class->getName() || $method->getNumberOfParameters() > 0) {
            continue;
        }
        $rows = array();
        foreach ($method->invoke(null) as $name => $args) {
            $rows[] = array('name' => (string) $name, 'args' => export($args));
        }
        $providers[$class->getShortName().'::'.$method->getName()] = $rows;
    }
}
ksort($providers);

$flags = JSON_UNESCAPED_SLASHES | JSON_UNESCAPED_UNICODE | JSON_PRESERVE_ZERO_FRACTION;
$lines = array();
foreach ($providers as $name => $rows) {
    $encoded = array();
    foreach ($rows as $row) {
        $encoded[] = '      '.json_encode($row, $flags);
    }
    $lines[] = '    '.json_encode($name).": [\n".implode(",\n", $encoded)."\n    ]";
}
file_put_contents(__DIR__.'/cases.json', "{\n  \"source\": \"https://github.com/composer/semver\",\n  \"commit\": ".json_encode($commit).",\n  \"providers\": {\n".implode(",\n", $lines)."\n  }\n}\n");
