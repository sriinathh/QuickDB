package dev.quickdb;

/**
 * Structured exception thrown when the QuickDB server returns an error response
 * or a client transport failure occurs.
 */
public class QuickException extends RuntimeException {
    private final int statusCode;
    private final String code;

    public QuickException(int statusCode, String code, String message) {
        super(formatMessage(statusCode, code, message));
        this.statusCode = statusCode;
        this.code = code == null ? "" : code;
    }

    public QuickException(String message, Throwable cause) {
        super(message, cause);
        this.statusCode = 0;
        this.code = "";
    }

    private static String formatMessage(int statusCode, String code, String message) {
        if (code != null && !code.isEmpty()) {
            return "quickdb (" + statusCode + " " + code + "): " + message;
        }
        return "quickdb (" + statusCode + "): " + message;
    }

    public int getStatusCode() {
        return statusCode;
    }

    public String getCode() {
        return code;
    }
}
