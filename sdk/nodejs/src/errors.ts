export class QuickError extends Error {
  readonly statusCode: number;
  readonly code: string;

  constructor(statusCode: number, code: string, message: string) {
    super(code ? `quickdb (${statusCode} ${code}): ${message}` : `quickdb (${statusCode}): ${message}`);
    this.name = "QuickError";
    this.statusCode = statusCode;
    this.code = code;
  }
}

export class QuickTimeoutError extends Error {
  constructor(timeoutMs: number) {
    super(`quickdb: request timed out after ${timeoutMs}ms`);
    this.name = "QuickTimeoutError";
  }
}
