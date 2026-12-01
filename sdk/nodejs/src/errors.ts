export class SonaError extends Error {
  readonly statusCode: number;
  readonly code: string;

  constructor(statusCode: number, code: string, message: string) {
    super(code ? `sonadb (${statusCode} ${code}): ${message}` : `sonadb (${statusCode}): ${message}`);
    this.name = "SonaError";
    this.statusCode = statusCode;
    this.code = code;
  }
}

export class SonaTimeoutError extends Error {
  constructor(timeoutMs: number) {
    super(`sonadb: request timed out after ${timeoutMs}ms`);
    this.name = "SonaTimeoutError";
  }
}
