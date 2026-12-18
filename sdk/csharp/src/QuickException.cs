namespace QuickDB;

public class QuickException : Exception
{
    public int StatusCode { get; }
    public string Code { get; }

    public QuickException(int statusCode, string code, string message)
        : base(string.IsNullOrWhiteSpace(code) ? $"quickdb ({statusCode}): {message}" : $"quickdb ({statusCode} {code}): {message}")
    {
        StatusCode = statusCode;
        Code = code;
    }
}

public class QuickTimeoutException : QuickException
{
    public QuickTimeoutException(TimeSpan timeout)
        : base(408, "TIMEOUT", $"request timed out after {(int)timeout.TotalMilliseconds}ms")
    {
    }
}
