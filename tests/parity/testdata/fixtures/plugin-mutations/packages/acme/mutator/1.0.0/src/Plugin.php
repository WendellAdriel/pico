<?php

namespace Acme\Mutator;

use Composer\Composer;
use Composer\IO\IOInterface;
use Composer\Package\BasePackage;
use Composer\Package\Link;
use Composer\Plugin\PluginInterface;
use Composer\Semver\VersionParser;

// Changes the project the way merge and repository plugins do, so Pico must sync each change to Go.
class Plugin implements PluginInterface
{
    public function activate(Composer $composer, IOInterface $io)
    {
        $repository = ['type' => 'package', 'package' => [[
            'name' => 'acme/extra',
            'version' => '1.0.0',
            'dist' => ['type' => 'zip', 'url' => 'dist/acme-extra-1.0.0.zip'],
            'autoload' => ['psr-4' => ['Acme\\Extra\\' => 'src/']],
        ]]];
        $repository = $composer->getRepositoryManager()->createRepository('package', $repository);
        $composer->getRepositoryManager()->prependRepository($repository);

        $root = $composer->getPackage();
        // wikimedia/composer-merge-plugin puts the repository objects it adds on the root package too.
        $root->setRepositories(array_merge([$repository], $root->getRepositories()));
        $constraint = (new VersionParser())->parseConstraints('^1.0');
        $root->setRequires($root->getRequires() + [
            'acme/extra' => new Link($root->getName(), 'acme/extra', $constraint, Link::TYPE_REQUIRE, '^1.0'),
        ]);

        if (getenv('ACME_MERGE_BETA')) {
            $this->mergeBeta($composer);
        }

        $composer->getConfig()->merge(['config' => ['optimize-autoloader' => true]]);
        $io->write('acme/mutator changed the project');
    }

    // Merges a beta requirement, an inline alias and a suggestion, as wikimedia/composer-merge-plugin does.
    private function mergeBeta(Composer $composer)
    {
        $composer->getRepositoryManager()->prependRepository($composer->getRepositoryManager()->createRepository('package', [
            'package' => [
                ['name' => 'acme/beta', 'version' => '1.0.0', 'type' => 'metapackage'],
                ['name' => 'acme/beta', 'version' => '1.1.0-beta1', 'type' => 'metapackage'],
            ],
        ]));
        $root = $composer->getPackage();
        $constraint = (new VersionParser())->parseConstraints('^1.0@beta');
        $root->setRequires($root->getRequires() + [
            'acme/beta' => new Link($root->getName(), 'acme/beta', $constraint, Link::TYPE_REQUIRE, '^1.0@beta'),
        ]);
        $root->setStabilityFlags($root->getStabilityFlags() + ['acme/beta' => BasePackage::STABILITY_BETA]);
        // The gap in the keys is what array_filter leaves.
        $root->setAliases($root->getAliases() + [1 => [
            'package' => 'acme/extra', 'version' => '1.0.0.0', 'alias' => '1.0.1', 'alias_normalized' => '1.0.1.0',
        ]]);
        $root->setSuggests($root->getSuggests() + ['acme/suggested' => 'for the merged features']);
    }

    public function deactivate(Composer $composer, IOInterface $io)
    {
    }

    public function uninstall(Composer $composer, IOInterface $io)
    {
    }
}
