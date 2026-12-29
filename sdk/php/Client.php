<?php
declare(strict_types=1);
namespace HopAxis;

use InvalidArgumentException;
use RuntimeException;

final class APIError extends RuntimeException {}

final class Client
{
    private string $base;

    public function __construct(
        string $origin,
        private readonly string $token,
        private readonly ?string $caFile = null,
        private readonly int $timeout = 15,
    ) {
        $parts = parse_url($origin);
        if (!$parts || ($parts['scheme'] ?? '') !== 'https' || empty($parts['host'])
            || isset($parts['user']) || isset($parts['query']) || isset($parts['fragment'])
            || !in_array($parts['path'] ?? '', ['', '/'], true)
            || str_contains($origin, '\\') || preg_match('/[\x00-\x20\x7f]/', $origin)) {
            throw new InvalidArgumentException('Expected an HTTPS origin');
        }
        if (!preg_match('/\A[A-Za-z0-9_-]+\z/', $token) || $timeout < 1) {
            throw new InvalidArgumentException('Invalid API key or timeout');
        }
        $this->base = rtrim($origin, '/') . '/api/v2/';
    }

    private static function id(string $id): string
    {
        if (!preg_match('/\A[A-Za-z0-9][A-Za-z0-9_.-]{0,63}\z/', $id)) {
            throw new InvalidArgumentException('Invalid HopAxis ID');
        }
        return $id;
    }

    private function request(string $path, ?array $body = null): array
    {
        $h = curl_init($this->base . $path);
        $options = [
            CURLOPT_HTTPHEADER => [
                'Authorization: Bearer ' . $this->token,
                'Accept: application/json', 'Content-Type: application/json',
            ],
            CURLOPT_FOLLOWLOCATION => false,
            CURLOPT_RETURNTRANSFER => true,
            CURLOPT_SSL_VERIFYPEER => true,
            CURLOPT_SSL_VERIFYHOST => 2,
            CURLOPT_TIMEOUT => $this->timeout,
        ];
        if ($this->caFile !== null) {
            $options[CURLOPT_CAINFO] = $this->caFile;
        }
        if ($body !== null) {
            $options[CURLOPT_POSTFIELDS] = json_encode((object)$body, JSON_THROW_ON_ERROR);
        }
        if (!curl_setopt_array($h, $options)) {
            throw new RuntimeException('Cannot configure HTTPS client');
        }
        $raw = curl_exec($h);
        if ($raw === false) {
            throw new RuntimeException(curl_error($h), curl_errno($h));
        }
        $status = (int)curl_getinfo($h, CURLINFO_RESPONSE_CODE);
        $value = json_decode($raw, true);
        if (!is_array($value) || $status !== 200) {
            throw new APIError($value['error'] ?? 'Invalid HopAxis response', $status);
        }
        return $value;
    }

    public function state(): array { return $this->request('state'); }

    public function preview(int $revision, array $catalog): array
    {
        foreach (['nodes', 'mappings', 'templates', 'services'] as $key) {
            if (!array_key_exists($key, $catalog)) {
                throw new InvalidArgumentException('Full catalog required');
            }
        }
        return $this->request('plans', compact('revision', 'catalog'));
    }

    public function apply(string $id): array
    {
        return $this->request('plans/' . self::id($id) . '/apply', [])['job'];
    }

    public function job(string $id): array { return $this->request('jobs/' . self::id($id)); }

    public function cancel(string $id): array
    {
        return $this->request('jobs/' . self::id($id) . '/cancel', []);
    }

    public function rollbackPreview(int $revision): array
    {
        return $this->request("history/$revision/preview", []);
    }

    public function endpoints(string $serviceId): array
    {
        return $this->request('services/' . self::id($serviceId) . '/endpoints');
    }
}
