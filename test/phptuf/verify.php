<?php

/**
 * Verifies a repository written by tufpub the way Joomla does: php-tuf 1.0.3,
 * a client that only knows root version 1, then refresh and download.
 *
 * Usage: php verify.php <repo dir> <targets dir> <target path>...
 */

use GuzzleHttp\Promise\Create;
use GuzzleHttp\Promise\PromiseInterface;
use GuzzleHttp\Psr7\Utils;
use Tuf\Client\DurableStorage\FileStorage;
use Tuf\Client\Updater;
use Tuf\Exception\RepoFileNotFound;
use Tuf\Loader\LoaderInterface;
use Tuf\Loader\SizeCheckingLoader;

require __DIR__ . '/vendor/autoload.php';

final class DirLoader implements LoaderInterface
{
    public function __construct(private readonly array $dirs)
    {
    }

    public function load(string $locator, int $maxBytes): PromiseInterface
    {
        foreach ($this->dirs as $dir) {
            if (is_file($dir . '/' . $locator)) {
                return Create::promiseFor(Utils::streamFor(file_get_contents($dir . '/' . $locator)));
            }
        }

        throw new RepoFileNotFound("$locator not found");
    }
}

[$repo, $targets] = [$argv[1], $argv[2]];
$state = sys_get_temp_dir() . '/tufpub-client-' . bin2hex(random_bytes(4));
mkdir($state);
copy($repo . '/metadata/1.root.json', $state . '/root.json');

try {
    $updater = new Updater(new SizeCheckingLoader(new DirLoader([$repo . '/metadata', $targets])), new FileStorage($state));
    $updater->refresh();

    foreach (array_slice($argv, 3) as $path) {
        $size = $updater->download($path)->wait()->getSize();
        echo "ok   $path ($size bytes)\n";
    }

    $ts = json_decode(file_get_contents($state . '/timestamp.json'), true)['signed'];
    echo 'ok   timestamp version ' . $ts['version'] . ', expires ' . $ts['expires'] . "\n";
} catch (\Throwable $e) {
    echo 'FAIL ' . (new \ReflectionClass($e))->getShortName() . ': ' . $e->getMessage() . "\n";
    exit(1);
}
