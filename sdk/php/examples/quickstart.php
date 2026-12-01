<?php

declare(strict_types=1);

require_once __DIR__ . '/../src/SonaException.php';
require_once __DIR__ . '/../src/SonaTimeoutException.php';
require_once __DIR__ . '/../src/SonaTransaction.php';
require_once __DIR__ . '/../src/SonaClient.php';

use SonaDB\SonaClient;

$client = new SonaClient('http://127.0.0.1:7070', 'shop');
$health = $client->health();
echo "SONA DB status: {$health['status']} (LSN {$health['last_lsn']})\n";

$client->createDatabase('shop');
$client->query('CREATE TABLE IF NOT EXISTS users (id INT PRIMARY KEY, name TEXT NOT NULL);');
$prep = $client->prepare('INSERT INTO users (id, name) VALUES ($1, $2);');
$client->executePrepared($prep['id'], [1, 'Ada Lovelace']);

$rows = $client->query('SELECT id, name FROM users WHERE id = $1;', null, [1]);
print_r($rows);
