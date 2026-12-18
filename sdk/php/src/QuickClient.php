<?php

declare(strict_types=1);

namespace QuickDB;

use InvalidArgumentException;

class QuickClient
{
    private string $baseUrl;
    private string $database;
    private string $apiKey;
    private string $token;
    private float $timeoutSeconds;
    /** @var callable */
    private $transport;

    /**
     * @param callable|null $transport fn(string $method, string $url, array $headers, ?string $body, float $timeout): array{0:int,1:string}
     */
    public function __construct(
        string $baseUrl = 'http://127.0.0.1:7070',
        string $database = '',
        string $apiKey = '',
        string $token = '',
        float $timeoutSeconds = 10.0,
        ?callable $transport = null,
    ) {
        $this->baseUrl = rtrim($baseUrl, '/');
        $this->database = trim($database);
        $this->apiKey = trim($apiKey);
        $this->token = trim($token);
        $this->timeoutSeconds = $timeoutSeconds > 0 ? $timeoutSeconds : 10.0;
        $this->transport = $transport ?? [self::class, 'streamTransport'];
    }

    public function useDatabase(string $name): self
    {
        $this->database = trim($name);
        return $this;
    }

    public function setApiKey(string $apiKey): self
    {
        $this->apiKey = trim($apiKey);
        return $this;
    }

    public function setToken(string $token): self
    {
        $this->token = trim($token);
        return $this;
    }

    /** @return array<string, mixed> */
    public function login(string $username, string $password): array
    {
        $res = $this->request('POST', '/api/v1/auth/login', [
            'username' => $username,
            'password' => $password,
        ]);
        if (!empty($res['token'])) {
            $this->token = (string) $res['token'];
        }
        return $res;
    }

    /** @return array<string, mixed> */
    public function health(): array
    {
        return $this->request('GET', '/healthz');
    }

    /** @return array<string, mixed> */
    public function createDatabase(string $name): array
    {
        return $this->request('POST', '/api/v1/databases', ['name' => $name]);
    }

    public function dropDatabase(string $name): void
    {
        $this->request('DELETE', '/api/v1/databases/' . rawurlencode($name));
    }

    /** @return array<int, array<string, mixed>> */
    public function listDatabases(): array
    {
        $res = $this->request('GET', '/api/v1/databases');
        return $res['databases'] ?? [];
    }

    /** @return array<string, mixed> */
    public function createTable(string $table, ?string $database = null): array
    {
        $db = $this->requireDatabase($database);
        return $this->request('POST', '/api/v1/databases/' . rawurlencode($db) . '/tables', ['name' => $table]);
    }

    public function dropTable(string $table, ?string $database = null): void
    {
        $db = $this->requireDatabase($database);
        $this->request('DELETE', '/api/v1/databases/' . rawurlencode($db) . '/tables/' . rawurlencode($table));
    }

    /** @return array<int, array<string, mixed>> */
    public function listTables(?string $database = null): array
    {
        $db = $this->requireDatabase($database);
        $res = $this->request('GET', '/api/v1/databases/' . rawurlencode($db) . '/tables');
        return $res['tables'] ?? [];
    }

    /** @return array<string, mixed> */
    public function insert(string $table, string $key, mixed $value, ?string $database = null): array
    {
        $db = $this->requireDatabase($database);
        return $this->request(
            'POST',
            '/api/v1/databases/' . rawurlencode($db) . '/tables/' . rawurlencode($table) . '/records',
            ['key' => $key, 'value' => $value],
        );
    }

    /** @return array<string, mixed> */
    public function get(string $table, string $key, ?string $database = null): array
    {
        $db = $this->requireDatabase($database);
        return $this->request(
            'GET',
            '/api/v1/databases/' . rawurlencode($db) . '/tables/' . rawurlencode($table) . '/records/' . rawurlencode($key),
        );
    }

    /** @return array<string, mixed> */
    public function update(string $table, string $key, mixed $value, ?string $database = null): array
    {
        $db = $this->requireDatabase($database);
        return $this->request(
            'PUT',
            '/api/v1/databases/' . rawurlencode($db) . '/tables/' . rawurlencode($table) . '/records/' . rawurlencode($key),
            ['value' => $value],
        );
    }

    public function delete(string $table, string $key, ?string $database = null): void
    {
        $db = $this->requireDatabase($database);
        $this->request(
            'DELETE',
            '/api/v1/databases/' . rawurlencode($db) . '/tables/' . rawurlencode($table) . '/records/' . rawurlencode($key),
        );
    }

    /** @return array<int, array<string, mixed>> */
    public function scan(string $table, ?string $database = null): array
    {
        $db = $this->requireDatabase($database);
        $res = $this->request(
            'GET',
            '/api/v1/databases/' . rawurlencode($db) . '/tables/' . rawurlencode($table) . '/records',
        );
        return $res['records'] ?? [];
    }

    /**
     * @param array<int, mixed>|null $params
     * @return array<string, mixed>
     */
    public function query(string $sql, ?string $database = null, ?array $params = null): array
    {
        $db = trim($database ?? $this->database);
        $payload = ['sql' => $sql];
        if ($params !== null && count($params) > 0) {
            $payload['params'] = array_values($params);
        }
        if ($db !== '') {
            return $this->request('POST', '/api/v1/databases/' . rawurlencode($db) . '/query', $payload);
        }
        return $this->request('POST', '/api/v1/query', $payload);
    }

    /** @return array<string, mixed> */
    public function prepare(string $sql, ?string $database = null): array
    {
        $db = trim($database ?? $this->database);
        $payload = ['sql' => $sql];
        if ($db !== '') {
            $payload['database'] = $db;
        }
        return $this->request('POST', '/api/v1/prepared', $payload);
    }

    /**
     * @param array<int, mixed>|null $params
     * @return array<string, mixed>
     */
    public function executePrepared(string $id, ?array $params = null): array
    {
        $payload = ($params !== null && count($params) > 0) ? ['params' => array_values($params)] : [];
        return $this->request('POST', '/api/v1/prepared/' . rawurlencode($id) . '/execute', $payload);
    }

    public function closePrepared(string $id): void
    {
        $this->request('DELETE', '/api/v1/prepared/' . rawurlencode($id));
    }

    /** @return array<string, mixed> */
    public function replicationStatus(): array
    {
        return $this->request('GET', '/api/v1/replication/status');
    }

    public function beginTransaction(string $isolationLevel = ''): QuickTransaction
    {
        $body = trim($isolationLevel) !== '' ? ['isolation_level' => $isolationLevel] : null;
        $res = $this->request('POST', '/api/v1/transactions', $body);
        return new QuickTransaction(
            $this,
            (int) $res['transaction_id'],
            (string) ($res['isolation_level'] ?? 'SERIALIZABLE'),
            (string) ($res['state'] ?? 'ACTIVE'),
        );
    }

    public function requireDatabase(?string $override): string
    {
        $db = trim($override ?? $this->database);
        if ($db === '') {
            throw new InvalidArgumentException('quickdb: no database selected; call useDatabase() or pass database');
        }
        return $db;
    }

    /** @return array<string, mixed> */
    public function request(string $method, string $path, mixed $body = null): array
    {
        $headers = [];
        $payload = null;
        if ($body !== null) {
            $headers['Content-Type'] = 'application/json';
            $payload = json_encode($body, JSON_THROW_ON_ERROR);
        }
        if ($this->apiKey !== '') {
            $headers['X-API-Key'] = $this->apiKey;
        } elseif ($this->token !== '') {
            $headers['Authorization'] = 'Bearer ' . $this->token;
        }

        [$status, $raw] = ($this->transport)($method, $this->baseUrl . $path, $headers, $payload, $this->timeoutSeconds);
        $decoded = trim($raw) !== '' ? json_decode($raw, true) : [];

        if ($status >= 400) {
            $code = '';
            $message = trim($raw) !== '' ? $raw : "HTTP {$status}";
            if (is_array($decoded) && isset($decoded['error']) && is_array($decoded['error'])) {
                $code = (string) ($decoded['error']['code'] ?? '');
                $message = (string) ($decoded['error']['message'] ?? $message);
            }
            throw new QuickException($status, $code, $message);
        }

        return is_array($decoded) ? $decoded : [];
    }

    /**
     * @param array<string, string> $headers
     * @return array{0:int,1:string}
     */
    private static function streamTransport(string $method, string $url, array $headers, ?string $body, float $timeout): array
    {
        $headerLines = [];
        foreach ($headers as $k => $v) {
            $headerLines[] = "{$k}: {$v}";
        }
        $context = stream_context_create([
            'http' => [
                'method' => $method,
                'header' => implode("\r\n", $headerLines),
                'content' => $body ?? '',
                'timeout' => $timeout,
                'ignore_errors' => true,
            ],
        ]);
        $raw = @file_get_contents($url, false, $context);
        $metaHeaders = $http_response_header ?? [];
        if ($raw === false) {
            throw new QuickTimeoutException($timeout);
        }
        $status = 200;
        if (!empty($metaHeaders[0]) && preg_match('/\s(\d{3})\s/', $metaHeaders[0], $m)) {
            $status = (int) $m[1];
        }
        return [$status, $raw];
    }
}
