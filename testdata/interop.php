<?php
// Optional local interoperability fixture. Exercise the actual PHP package.
declare(strict_types=1);
use Illuminate\Config\Repository;
use Illuminate\Container\Container;
use Illuminate\Filesystem\Filesystem;
use NexusScholar\LaravelTenantSqlite\Services\TenantArtifacts;
use NexusScholar\LaravelTenantSqlite\Support\TenantContext;

[, $checkout, $dir, $action] = $argv;
require $checkout.'/vendor/autoload.php';
Container::getInstance()->instance('config', new Repository([
    'tenant-database' => ['backup' => ['directory' => $dir]],
]));
$artifacts = new TenantArtifacts(new Filesystem());
if ($action === 'export') {
    $path = $dir.'/source.sqlite';
    $db = new PDO('sqlite:'.$path);
    $db->exec("CREATE TABLE notes (id INTEGER PRIMARY KEY, title TEXT NOT NULL)");
    $db->exec("INSERT INTO notes VALUES (1,'ملاحظات')");
    unset($db);
    $result = $artifacts->export(new TenantContext('alpha', 'workspace', 1, $path));
    if (!rename($result->path, $dir.'/php.zip')) {
        throw new RuntimeException('Cannot move PHP fixture');
    }
} elseif ($action === 'verify') {
    $stage = $dir.'/returned.sqlite';
    $result = $artifacts->stage($dir.'/go.zip', $stage);
    $db = new PDO('sqlite:'.$stage);
    $titles = $db->query('SELECT title FROM notes ORDER BY id')->fetchAll(PDO::FETCH_COLUMN);
    if ($result->tenantKey !== 'alpha' || $titles !== ['ملاحظات','Go']) {
        throw new RuntimeException('Return trip lost identity or data');
    }
} else {
    throw new InvalidArgumentException('Unknown operation');
}
