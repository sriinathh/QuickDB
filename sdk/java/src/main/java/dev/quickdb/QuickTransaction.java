package dev.quickdb;

import java.util.Map;

/**
 * Represents an active ACID transaction on the QuickDB server.
 */
public class QuickTransaction implements AutoCloseable {
    private final QuickClient client;
    private final long transactionId;
    private final String isolationLevel;
    private String state;

    QuickTransaction(QuickClient client, long transactionId, String isolationLevel, String state) {
        this.client = client;
        this.transactionId = transactionId;
        this.isolationLevel = isolationLevel;
        this.state = state;
    }

    public long getTransactionId() {
        return transactionId;
    }

    public String getIsolationLevel() {
        return isolationLevel;
    }

    public String getState() {
        return state;
    }

    public Map<String, Object> query(String sql) {
        return query(sql, null);
    }

    public Map<String, Object> query(String sql, String databaseOverride) {
        String db = client.requireDatabase(databaseOverride);
        return client.request(
                "POST",
                "/api/v1/transactions/" + transactionId + "/query",
                Map.of("database", db, "sql", sql)
        );
    }

    public void commit() {
        Map<String, Object> res = client.request("POST", "/api/v1/transactions/" + transactionId + "/commit", null);
        this.state = String.valueOf(res.getOrDefault("state", "COMMITTED"));
    }

    public void rollback() {
        Map<String, Object> res = client.request("POST", "/api/v1/transactions/" + transactionId + "/rollback", null);
        this.state = String.valueOf(res.getOrDefault("state", "ABORTED"));
    }

    @Override
    public void close() {
        if ("ACTIVE".equals(state)) {
            rollback();
        }
    }
}
