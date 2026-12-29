<?php
declare(strict_types=1);
require dirname(__DIR__) . '/php/NodeInject.php';

use HopAxis\{Client, APIError, NodeInject};

function check(bool $pass): void {
    if (!$pass) throw new RuntimeException('assertion failed');
}

$reader = new Client(getenv('SDK_ORIGIN'), getenv('SDK_READ'), getenv('SDK_CA'));
$writer = new Client(getenv('SDK_ORIGIN'), getenv('SDK_WRITE'), getenv('SDK_CA'));
$fixture = new Client(getenv('SDK_FIXTURE'), 'fixture', getenv('SDK_CA'));
check($fixture->state()['plan']['listeners'] === json_decode(getenv('SDK_EXPECTED'), true));
$state = $reader->state();
check($state['keys'] === null && !array_key_exists('resources', $state['nodes'][0]));
check(!array_key_exists('staff', $state));
check(!array_intersect($state['nodes'][0]['drivers'], ['plugins-v1', 'bbr-write-v1']));
check($state['catalog']['services'][0]['groups'] === ['测试', '本地']);
check($state['catalog']['services'][1]['targets']['strategy'] === 'ip_hash');
check($state['catalog']['destinations'][0]['id'] === 'land');
check($state['catalog']['entry_groups'][0]['id'] === 'in' && $state['catalog']['exit_groups'][0]['id'] === 'out');
$grouped = json_decode(getenv('SDK_GROUP_CATALOG'), true, 512, JSON_THROW_ON_ERROR);
$plan = $writer->preview($state['revision'], $grouped)['plan'];
$edge = array_column($plan['listeners'], null, 'node_id')['edge'];
check($edge['node_limits']['dynamic']['direction'] === 'max');
check($edge['relay_paths'][0]['exits'][0]['carrier'] === 'mux-wss');
check(count($edge['relay_paths'][0]['relay_chain']) === 2);
$variant = $state['catalog'];
$variant['nodes'][] = ['id' => '0', 'address' => '192.0.2.8', 'pool' => '25001'];
$variant['nodes'][0]['reachable_from'] = ['0' => '192.0.2.9'];
$variant['nodes'][0]['limits'] = [];
$variant['templates'][0]['transport'] = [];
$variant['templates'][0]['entry_group'] = 'in';
$variant['templates'][0]['group_path'] = [];
$variant['templates'][0]['paths'] = [];
$variant['services'][0]['limits'] = [];
$roundTrip = $writer->preview($state['revision'], $variant);
check($roundTrip['plan']['listeners'][0]['transport'] === []);
$pool = $variant['services'][1];
$pool['disabled'] = false;
$pool['port'] = $variant['services'][0]['port'];
$variant['services'] = [$pool];
$pooled = $writer->preview($state['revision'], $variant);
check($pooled['plan']['listeners'][0]['targets'] === $pool['targets']);
unset($variant['services'][0]['targets']);
unset($variant['templates'][0]['entry_group'], $variant['templates'][0]['group_path']);
$variant['templates'][0]['driver'] = 'fxp-v3';
$variant['templates'][0]['paths'] = [['entry' => 'edge', 'hops' => ['0']]];
$links = $writer->preview($state['revision'], $variant)['plan']['listeners'];
check(count($links) === 2 && $links[1]['fxp']['endpoint'] === '192.0.2.8:25001');
check($links[1]['fxp']['link_id'] === $links[0]['id']);
foreach ($links as $link) {
    check(!array_key_exists('key', $link['fxp']));
}
try {
    $reader->preview($state['revision'], $state['catalog']);
    check(false);
} catch (APIError $e) {
    check($e->getCode() === 403);
}
$legacy = $state['catalog'];
unset($legacy['entry_groups'], $legacy['exit_groups'], $legacy['destinations']);
$plan = $writer->preview($state['revision'], $legacy);
check($plan['plan']['listeners'][0]['limits']['reset_day'] === 3);
check($plan['plan']['listeners'][0]['transport']['proxy_send'] === 'v2');
$job = $writer->apply($plan['id']);
check($reader->job($job['id'])['status'] === 'succeeded');
check($writer->apply($plan['id'])['revision'] === $job['revision']);
$node = (new NodeInject($reader))->expand(['sni' => 'hk.example.com'], 'app')['edge'];
check($node['sni'] === 'hk.example.com' && $node['host'] . ':' . $node['port'] === getenv('SDK_ENTRY'));
