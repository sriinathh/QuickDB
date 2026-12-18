<?php

declare(strict_types=1);

namespace QuickDB;

use RuntimeException;

class QuickException extends RuntimeException
{
    public readonly int $statusCode;
    public readonly string $errorCode;

    public function __construct(int $statusCode, string $errorCode, string $message)
    {
        $this->statusCode = $statusCode;
        $this->errorCode = $errorCode;
        $prefix = $errorCode !== '' ? "quickdb ({$statusCode} {$errorCode})" : "quickdb ({$statusCode})";
        parent::__construct("{$prefix}: {$message}", $statusCode);
    }
}
