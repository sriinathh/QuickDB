<?php

declare(strict_types=1);

namespace SonaDB;

use RuntimeException;

class SonaException extends RuntimeException
{
    public readonly int $statusCode;
    public readonly string $errorCode;

    public function __construct(int $statusCode, string $errorCode, string $message)
    {
        $this->statusCode = $statusCode;
        $this->errorCode = $errorCode;
        $prefix = $errorCode !== '' ? "sonadb ({$statusCode} {$errorCode})" : "sonadb ({$statusCode})";
        parent::__construct("{$prefix}: {$message}", $statusCode);
    }
}
