<?php
declare(strict_types=1);
namespace HopAxis;

require_once __DIR__ . '/Client.php';

/** Call from trusted Xboard backend code, using an administrator-defined service ID. */
final class NodeInject
{
    public function __construct(private readonly Client $client) {}

    /** Keep protocol, SNI, authentication and other subscription fields unchanged. */
    public function expand(array $baseNode, string $serviceId): array
    {
        $lines = [];
        foreach ($this->client->endpoints($serviceId)['endpoints'] as $row) {
            $addr = parse_url('tcp://' . $row['endpoint']);
            if (!$addr || empty($addr['host']) || empty($addr['port'])) {
                throw new \UnexpectedValueException('Invalid published address');
            }
            $lines[$row['entry']] = array_replace($baseNode, [
                'host' => trim($addr['host'], '[]'),
                'port' => $addr['port'],
            ]);
        }
        return $lines;
    }
}
