"""Structured errors for the SONA DB Python SDK."""


class SonaError(Exception):
    """Raised when the SONA DB server returns a structured API error."""

    def __init__(self, status_code: int, code: str, message: str) -> None:
        self.status_code = status_code
        self.code = code
        self.message = message
        prefix = f"sonadb ({status_code} {code})" if code else f"sonadb ({status_code})"
        super().__init__(f"{prefix}: {message}")


class SonaTimeoutError(Exception):
    """Raised when a SONA DB request exceeds the configured timeout."""

    def __init__(self, timeout_seconds: float) -> None:
        self.timeout_seconds = timeout_seconds
        super().__init__(f"sonadb: request timed out after {timeout_seconds}s")
