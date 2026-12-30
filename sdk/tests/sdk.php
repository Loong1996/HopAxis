<?php
declare(strict_types=1);
require dirname(__DIR__) . '/php/NodeInject.php';

use HopAxis\{Client, APIError, NodeInject};

set_error_handler(static function(int $severity, string $message): never {
    throw new ErrorException($message, 0, $severity);
});

function check(bool $pass): void {
    if (!$pass) throw new RuntimeException('assertion failed');
}

$reader = new Client(getenv('SDK_ORIGIN'), getenv('SDK_READ'), getenv('SDK_CA'));
$writer = new Client(getenv('SDK_ORIGIN'), getenv('SDK_WRITE'), getenv('SDK_CA'));
$fixture = new Client(getenv('SDK_FIXTURE'), 'fixture', getenv('SDK_CA'));
check($fixture->state() === json_decode(getenv('SDK_EXPECTED'), true, 512, JSON_THROW_ON_ERROR));
$state = $reader->state();
check($state['keys'] === null && !array_key_exists('resources', $state['nodes'][0]));
check(!array_key_exists('staff', $state));
check(!array_key_exists('gost_wg_grants', $state['nodes'][0]));
check($state['catalog']['nodes'][0]['primary_ipv4'] === '192.0.2.7');
check($state['catalog']['nodes'][0]['primary_ipv6'] === '2001:db8::7');
check(!array_intersect($state['nodes'][0]['drivers'], ['plugins-v1', 'bbr-write-v1', 'bbr-tuning-v1']));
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
    check(!array_key_exists('v3_transport', $link['fxp']));
}
foreach (['tls', 'http', 'ws'] as $mode) {
    $variant['templates'][0]['fxp_v3_transport'] = $mode;
    $v3 = $writer->preview($state['revision'], $variant)['plan']['listeners'];
    if ($mode === 'tls') {
        check($v3 === $links);
    } else {
        check(count($v3) === 2 && $v3[1]['fxp']['link_id'] === $v3[0]['id']);
        foreach ($v3 as $listener) {
            check($listener['fxp']['v3_transport'] === $mode && !array_key_exists('key', $listener['fxp']));
        }
    }
}
$variant['templates'][0]['fxp_v3_options'] = ['host' => 'peer.example', 'path' => '/gateway', 'multiplex' => false];
foreach ($writer->preview($state['revision'], $variant)['plan']['listeners'] as $listener) {
    check($listener['fxp']['v3_options'] === $variant['templates'][0]['fxp_v3_options']);
    check(!array_key_exists('key', $listener['fxp']));
}
unset($variant['templates'][0]['fxp_v3_transport'], $variant['templates'][0]['fxp_v3_options']);
$variant['nodes'][0]['egress_ip'] = '10.0.0.1';
$variant['nodes'][1]['address'] = '10.0.0.2';
$variant['templates'][0]['driver'] = 'gost';
$variant['templates'][0]['wireguard'] = 'wg-test';
foreach (['tcp', 'mux-tcp'] as $carrier) {
    $variant['templates'][0]['carrier'] = $carrier;
    $private = $writer->preview($state['revision'], $variant)['plan']['listeners'];
    check(count($private) === 2 && $private[1]['tunnel']['endpoint'] === '10.0.0.2:25001');
    foreach ($private as $listener) {
        check($listener['wireguard'] === 'wg-test' && $listener['tunnel']['carrier'] === $carrier);
    }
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
