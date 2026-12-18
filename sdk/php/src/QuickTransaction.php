<?php

declare(strict_types=1);

namespace QuickDB;

class QuickTransaction
{
    public readonly int $id;
    public readonly string $isolationLevel;
    private string $state;
    private QuickClient $client;

    public function __construct(QuickClient $client, int $id, string $isolationLevel, string $state = 'ACTIVE')
    {
        $this->client = $client;
        $this->id = $id;
        $this->isolationLevel = $isolationLevel;
        $this->state = $state;
    }

    public function getState(): string
    {
        return $this->state;
    }

    /**
     * @param array<int, mixed>|null $params
     * @return array<string, mixed>
     */
    public function query(string $sql, ?string $databaseOverride = null, ?array $params = null): array
    {
        $db = $this->client->requireDatabase($databaseOverride);
        $payload = ['database' => $db, 'sql' => $sql];
        if ($params !== null && count($params) > 0) {
            $payload['params'] = array_values($params);
        }
        return $this->client->request('POST', "/api/v1/transactions/{$this->id}/query", $payload);
    }

    public function commit(): void
    {
        $res = $this->client->request('POST', "/api/v1/transactions/{$this->id}/commit");
        $this->state = (string) ($res['state'] ?? 'COMMITTED');
    }

    public function rollback(): void
    {
        $res = $this->client->request('POST', "/api/v1/transactions/{$this->id}/rollback");
        $this->state = (string) ($res['state'] ?? 'ABORTED');
    }
}
