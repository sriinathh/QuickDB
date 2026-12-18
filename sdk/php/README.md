# QuickDB PHP SDK

Zero-dependency official PHP 8.1+ client for QuickDB.

## Usage
```php
use QuickDB\QuickClient;

$client = new QuickClient('http://127.0.0.1:7070', 'shop');
$prep = $client->prepare('SELECT id, name FROM users WHERE id = $1');
$rows = $client->executePrepared($prep['id'], [1]);
```

## Run Tests
```bash
php -d zend.assertions=1 -d assert.exception=1 sdk/php/tests/QuickClientTest.php
```
