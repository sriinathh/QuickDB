namespace SonaDB;

public class SonaException : Exception
{
    public int StatusCode { get; }
    public string Code { get; }

    public SonaException(int statusCode, string code, string message)
        : base(string.IsNullOrWhiteSpace(code) ? $"sonadb ({statusCode}): {message}" : $"sonadb ({statusCode} {code}): {message}")
    {
        StatusCode = statusCode;
        Code = code;
    }
}

public class SonaTimeoutException : SonaException
{
    public SonaTimeoutException(TimeSpan timeout)
        : base(408, "TIMEOUT", $"request timed out after {(int)timeout.TotalMilliseconds}ms")
    {
    }
}
