<?php
declare(strict_types=1);
require dirname(__DIR__) . '/php/NodeInject.php';

use HopAxis\{Client, APIError, NodeInject};

function check(bool $pass): void {
    if (!$pass) throw new RuntimeException('assertion failed');
}

$reader = new Client(getenv('SDK_ORIGIN'), getenv('SDK_READ'), getenv('SDK_CA'));
$writer = new Client(getenv('SDK_ORIGIN'), getenv('SDK_WRITE'), getenv('SDK_CA'));
$state = $reader->state();
try {
    $reader->preview($state['revision'], $state['catalog']);
    check(false);
} catch (APIError $e) {
    check($e->getCode() === 403);
}
$plan = $writer->preview($state['revision'], $state['catalog']);
$job = $writer->apply($plan['id']);
check($reader->job($job['id'])['status'] === 'succeeded');
check($writer->apply($plan['id'])['revision'] === $job['revision']);
$node = (new NodeInject($reader))->expand(['sni' => 'hk.example.com'], 'app')['edge'];
check($node['sni'] === 'hk.example.com' && $node['host'] . ':' . $node['port'] === getenv('SDK_ENTRY'));
