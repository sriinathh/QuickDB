"""Structured errors for the QuickDB Python SDK."""


class QuickError(Exception):
    """Raised when the QuickDB server returns a structured API error."""

    def __init__(self, status_code: int, code: str, message: str) -> None:
        self.status_code = status_code
        self.code = code
        self.message = message
        prefix = f"quickdb ({status_code} {code})" if code else f"quickdb ({status_code})"
        super().__init__(f"{prefix}: {message}")


class QuickTimeoutError(Exception):
    """Raised when a QuickDB request exceeds the configured timeout."""

    def __init__(self, timeout_seconds: float) -> None:
        self.timeout_seconds = timeout_seconds
        super().__init__(f"quickdb: request timed out after {timeout_seconds}s")
