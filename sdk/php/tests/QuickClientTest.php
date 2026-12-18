<?php

declare(strict_types=1);

require_once __DIR__ . '/../src/QuickException.php';
require_once __DIR__ . '/../src/QuickTimeoutException.php';
require_once __DIR__ . '/../src/QuickTransaction.php';
require_once __DIR__ . '/../src/QuickClient.php';

use QuickDB\QuickClient;
use QuickDB\QuickException;
use QuickDB\QuickTimeoutException;

$store = [];
$seenAuth = null;

$transport = function (string $method, string $url, array $headers, ?string $body, float $timeout) use (&$store, &$seenAuth): array {
    if (isset($headers['Authorization'])) {
        $seenAuth = $headers['Authorization'];
    }
    $path = (string) parse_url($url, PHP_URL_PATH);

    if ($path === '/api/v1/auth/login' && $method === 'POST') {
        return [200, json_encode([
            'token' => 'php_tok_1',
            'token_type' => 'Bearer',
            'username' => 'phpdev',
            'role' => 'developer',
            'allowed_databases' => ['app'],
        ])];
    }
    if ($path === '/api/v1/databases/app/tables/users/records' && $method === 'POST') {
        $req = json_decode((string) $body, true);
        $store[$req['key']] = $req['value'];
        return [201, json_encode([
            'database' => 'app', 'table' => 'users', 'key' => $req['key'], 'value' => $req['value'], 'lsn' => 1,
        ])];
    }
    if ($path === '/api/v1/databases/app/tables/users/records/u1' && $method === 'GET') {
        if (!isset($store['u1'])) {
            return [404, json_encode(['error' => ['code' => 'NOT_FOUND', 'message' => 'key u1 not found']])];
        }
        return [200, json_encode([
            'database' => 'app', 'table' => 'users', 'key' => 'u1', 'value' => $store['u1'], 'lsn' => 1,
        ])];
    }
    if ($path === '/api/v1/databases/app/tables/users/records/u1' && $method === 'PUT') {
        $req = json_decode((string) $body, true);
        $store['u1'] = $req['value'];
        return [200, json_encode([
            'database' => 'app', 'table' => 'users', 'key' => 'u1', 'value' => $store['u1'], 'lsn' => 2,
        ])];
    }
    if ($path === '/api/v1/databases/app/tables/users/records/u1' && $method === 'DELETE') {
        unset($store['u1']);
        return [200, json_encode(['status' => 'deleted'])];
    }
    if ($path === '/api/v1/databases/app/query' && $method === 'POST') {
        $req = json_decode((string) $body, true);
        $p0 = $req['params'][0] ?? 1;
        return [200, json_encode([
            'columns' => ['id', 'name'], 'rows' => [[$p0, 'Ada']], 'rows_affected' => 1, 'duration_ms' => 0.2,
        ])];
    }
    if ($path === '/api/v1/prepared' && $method === 'POST') {
        return [201, json_encode(['id' => 'prep_php_1', 'database' => 'app', 'sql' => 'SELECT id FROM users WHERE id = $1'])];
    }
    if ($path === '/api/v1/prepared/prep_php_1/execute' && $method === 'POST') {
        $req = json_decode((string) $body, true);
        return [200, json_encode(['columns' => ['id'], 'rows' => [[$req['params'][0]]], 'rows_affected' => 1])];
    }
    if ($path === '/api/v1/prepared/prep_php_1' && $method === 'DELETE') {
        return [200, json_encode(['status' => 'closed'])];
    }
    if ($path === '/api/v1/replication/status' && $method === 'GET') {
        return [200, json_encode(['role' => 'primary', 'applied_lsn' => 14, 'local_last_lsn' => 14])];
    }
    if ($path === '/api/v1/transactions' && $method === 'POST') {
        return [201, json_encode(['transaction_id' => 5, 'isolation_level' => 'SERIALIZABLE', 'state' => 'ACTIVE'])];
    }
    if ($path === '/api/v1/transactions/5/commit' && $method === 'POST') {
        return [200, json_encode(['transaction_id' => 5, 'isolation_level' => 'SERIALIZABLE', 'state' => 'COMMITTED'])];
    }
    return [404, json_encode(['error' => ['code' => 'NOT_FOUND', 'message' => 'not found']])];
};

$client = new QuickClient('http://127.0.0.1:7070', '', '', '', 5.0, $transport);
$login = $client->login('phpdev', 'Pass#1234');
assert($login['token'] === 'php_tok_1');

$client->useDatabase('app');
$client->insert('users', 'u1', ['name' => 'Ada']);
$client->update('users', 'u1', ['name' => 'Ada Lovelace']);
$rec = $client->get('users', 'u1');
assert($rec['value']['name'] === 'Ada Lovelace');

$client->delete('users', 'u1');
$threw404 = false;
try {
    $client->get('users', 'u1');
} catch (QuickException $ex) {
    $threw404 = ($ex->statusCode === 404 && $ex->errorCode === 'NOT_FOUND');
}
assert($threw404);

$q = $client->query('SELECT id, name FROM users WHERE id = $1;', null, [42]);
assert($q['rows'][0][0] === 42);

$prep = $client->prepare('SELECT id FROM users WHERE id = $1');
assert($prep['id'] === 'prep_php_1');
$prepRes = $client->executePrepared($prep['id'], [99]);
assert($prepRes['rows'][0][0] === 99);
$client->closePrepared($prep['id']);

$rep = $client->replicationStatus();
assert($rep['role'] === 'primary');

$txn = $client->beginTransaction('SERIALIZABLE');
$txn->commit();
assert($txn->getState() === 'COMMITTED');
assert($seenAuth === 'Bearer php_tok_1');

$timeoutClient = new QuickClient('http://127.0.0.1:7070', '', '', '', 0.05, function () {
    throw new QuickTimeoutException(0.05);
});
$timedOut = false;
try {
    $timeoutClient->health();
} catch (QuickTimeoutException) {
    $timedOut = true;
}
assert($timedOut);

echo "PHP SDK tests passed!\n";
