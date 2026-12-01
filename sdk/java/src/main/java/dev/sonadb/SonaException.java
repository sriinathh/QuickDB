package dev.sonadb;

/**
 * Structured exception thrown when the SONA DB server returns an error response
 * or a client transport failure occurs.
 */
public class SonaException extends RuntimeException {
    private final int statusCode;
    private final String code;

    public SonaException(int statusCode, String code, String message) {
        super(formatMessage(statusCode, code, message));
        this.statusCode = statusCode;
        this.code = code == null ? "" : code;
    }

    public SonaException(String message, Throwable cause) {
        super(message, cause);
        this.statusCode = 0;
        this.code = "";
    }

    private static String formatMessage(int statusCode, String code, String message) {
        if (code != null && !code.isEmpty()) {
            return "sonadb (" + statusCode + " " + code + "): " + message;
        }
        return "sonadb (" + statusCode + "): " + message;
    }

    public int getStatusCode() {
        return statusCode;
    }

    public String getCode() {
        return code;
    }
}
