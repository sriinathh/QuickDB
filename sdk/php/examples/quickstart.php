<?php

declare(strict_types=1);

require_once __DIR__ . '/../src/QuickException.php';
require_once __DIR__ . '/../src/QuickTimeoutException.php';
require_once __DIR__ . '/../src/QuickTransaction.php';
require_once __DIR__ . '/../src/QuickClient.php';

use QuickDB\QuickClient;

$client = new QuickClient('http://127.0.0.1:7070', 'shop');
$health = $client->health();
echo "QuickDB status: {$health['status']} (LSN {$health['last_lsn']})\n";

$client->createDatabase('shop');
$client->query('CREATE TABLE IF NOT EXISTS users (id INT PRIMARY KEY, name TEXT NOT NULL);');
$prep = $client->prepare('INSERT INTO users (id, name) VALUES ($1, $2);');
$client->executePrepared($prep['id'], [1, 'Ada Lovelace']);

$rows = $client->query('SELECT id, name FROM users WHERE id = $1;', null, [1]);
print_r($rows);
