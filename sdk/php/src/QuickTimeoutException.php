<?php

declare(strict_types=1);

namespace QuickDB;

class QuickTimeoutException extends QuickException
{
    public function __construct(float $timeoutSeconds)
    {
        $ms = (int) round($timeoutSeconds * 1000);
        parent::__construct(408, 'TIMEOUT', "request timed out after {$ms}ms");
    }
}
