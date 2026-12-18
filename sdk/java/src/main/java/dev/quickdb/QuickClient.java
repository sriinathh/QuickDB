package dev.quickdb;

import java.net.URI;
import java.net.URLEncoder;
import java.net.http.HttpClient;
import java.net.http.HttpRequest;
import java.net.http.HttpResponse;
import java.net.http.HttpTimeoutException;
import java.nio.charset.StandardCharsets;
import java.time.Duration;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;

/**
 * Official zero-dependency Java 17 client for QuickDB.
 */
public class QuickClient {
    @FunctionalInterface
    public interface Transport {
        ResponseData send(String method, String url, Map<String, String> headers, String body, Duration timeout);
    }

    public record ResponseData(int statusCode, String body) {}

    private final String baseUrl;
    private final Duration timeout;
    private final Transport transport;

    private volatile String database;
    private volatile String apiKey;
    private volatile String token;

    public QuickClient() {
        this("http://127.0.0.1:7070", "", "", "", Duration.ofSeconds(10), null);
    }

    public QuickClient(String baseUrl, String database, String apiKey, String token, Duration timeout, Transport customTransport) {
        String cleanUrl = (baseUrl == null || baseUrl.isBlank()) ? "http://127.0.0.1:7070" : baseUrl.trim();
        while (cleanUrl.endsWith("/")) {
            cleanUrl = cleanUrl.substring(0, cleanUrl.length() - 1);
        }
        this.baseUrl = cleanUrl;
        this.database = database == null ? "" : database.trim();
        this.apiKey = apiKey == null ? "" : apiKey.trim();
        this.token = token == null ? "" : token.trim();
        this.timeout = (timeout == null || timeout.isNegative() || timeout.isZero()) ? Duration.ofSeconds(10) : timeout;
        this.transport = customTransport != null ? customTransport : defaultTransport(this.timeout);
    }

    private static Transport defaultTransport(Duration connectTimeout) {
        HttpClient http = HttpClient.newBuilder()
                .connectTimeout(connectTimeout)
                .build();
        return (method, url, headers, body, reqTimeout) -> {
            HttpRequest.Builder builder = HttpRequest.newBuilder()
                    .uri(URI.create(url))
                    .timeout(reqTimeout);
            headers.forEach(builder::header);
            HttpRequest.BodyPublisher pub = body == null
                    ? HttpRequest.BodyPublishers.noBody()
                    : HttpRequest.BodyPublishers.ofString(body, StandardCharsets.UTF_8);
            builder.method(method, pub);
            try {
                HttpResponse<String> resp = http.send(builder.build(), HttpResponse.BodyHandlers.ofString(StandardCharsets.UTF_8));
                return new ResponseData(resp.statusCode(), resp.body());
            } catch (HttpTimeoutException e) {
                throw new QuickException("quickdb: request timed out after " + reqTimeout.toMillis() + "ms", e);
            } catch (InterruptedException e) {
                Thread.currentThread().interrupt();
                throw new QuickException("quickdb: request interrupted", e);
            } catch (Exception e) {
                throw new QuickException("quickdb: request failed: " + e.getMessage(), e);
            }
        };
    }

    public QuickClient useDatabase(String name) {
        this.database = name == null ? "" : name.trim();
        return this;
    }

    public QuickClient setApiKey(String apiKey) {
        this.apiKey = apiKey == null ? "" : apiKey.trim();
        return this;
    }

    public QuickClient setToken(String token) {
        this.token = token == null ? "" : token.trim();
        return this;
    }

    public Map<String, Object> login(String username, String password) {
        Map<String, Object> res = request("POST", "/api/v1/auth/login", Map.of(
                "username", username,
                "password", password
        ));
        Object tok = res.get("token");
        if (tok != null) {
            this.token = String.valueOf(tok);
        }
        return res;
    }

    public Map<String, Object> health() {
        return request("GET", "/healthz", null);
    }

    public Map<String, Object> createDatabase(String name) {
        return request("POST", "/api/v1/databases", Map.of("name", name));
    }

    public void dropDatabase(String name) {
        request("DELETE", "/api/v1/databases/" + enc(name), null);
    }

    @SuppressWarnings("unchecked")
    public List<Object> listDatabases() {
        Map<String, Object> res = request("GET", "/api/v1/databases", null);
        Object dbs = res.get("databases");
        return dbs instanceof List<?> list ? (List<Object>) list : List.of();
    }

    public Map<String, Object> createTable(String table) {
        String db = requireDatabase(null);
        return request("POST", "/api/v1/databases/" + enc(db) + "/tables", Map.of("name", table));
    }

    public void dropTable(String table) {
        String db = requireDatabase(null);
        request("DELETE", "/api/v1/databases/" + enc(db) + "/tables/" + enc(table), null);
    }

    public Map<String, Object> insert(String table, String key, Object value) {
        String db = requireDatabase(null);
        return request("POST", "/api/v1/databases/" + enc(db) + "/tables/" + enc(table) + "/records", Map.of(
                "key", key,
                "value", value
        ));
    }

    public Map<String, Object> get(String table, String key) {
        String db = requireDatabase(null);
        return request("GET", "/api/v1/databases/" + enc(db) + "/tables/" + enc(table) + "/records/" + enc(key), null);
    }

    public Map<String, Object> update(String table, String key, Object value) {
        String db = requireDatabase(null);
        return request("PUT", "/api/v1/databases/" + enc(db) + "/tables/" + enc(table) + "/records/" + enc(key), Map.of(
                "value", value
        ));
    }

    public void delete(String table, String key) {
        String db = requireDatabase(null);
        request("DELETE", "/api/v1/databases/" + enc(db) + "/tables/" + enc(table) + "/records/" + enc(key), null);
    }

    public Map<String, Object> scan(String table) {
        String db = requireDatabase(null);
        return request("GET", "/api/v1/databases/" + enc(db) + "/tables/" + enc(table) + "/records", null);
    }

    public Map<String, Object> query(String sql) {
        return query(sql, null, null);
    }

    public Map<String, Object> query(String sql, String databaseOverride) {
        return query(sql, databaseOverride, null);
    }

    public Map<String, Object> query(String sql, String databaseOverride, List<Object> params) {
        String db = (databaseOverride != null ? databaseOverride : this.database).trim();
        Map<String, Object> payload = new LinkedHashMap<>();
        payload.put("sql", sql);
        if (params != null && !params.isEmpty()) {
            payload.put("params", params);
        }
        if (!db.isEmpty()) {
            return request("POST", "/api/v1/databases/" + enc(db) + "/query", payload);
        }
        return request("POST", "/api/v1/query", payload);
    }

    public Map<String, Object> prepare(String sql, String databaseOverride) {
        String db = (databaseOverride != null ? databaseOverride : this.database).trim();
        Map<String, Object> payload = new LinkedHashMap<>();
        if (!db.isEmpty()) {
            payload.put("database", db);
        }
        payload.put("sql", sql);
        return request("POST", "/api/v1/prepared", payload);
    }

    public Map<String, Object> executePrepared(String id, List<Object> params) {
        Map<String, Object> payload = new LinkedHashMap<>();
        if (params != null && !params.isEmpty()) {
            payload.put("params", params);
        }
        return request("POST", "/api/v1/prepared/" + enc(id) + "/execute", payload);
    }

    public void closePrepared(String id) {
        request("DELETE", "/api/v1/prepared/" + enc(id), null);
    }

    public Map<String, Object> replicationStatus() {
        return request("GET", "/api/v1/replication/status", null);
    }

    public QuickTransaction beginTransaction(String isolationLevel) {
        Map<String, Object> body = (isolationLevel != null && !isolationLevel.isBlank())
                ? Map.of("isolation_level", isolationLevel)
                : null;
        Map<String, Object> res = request("POST", "/api/v1/transactions", body);
        long id = ((Number) res.get("transaction_id")).longValue();
        String iso = String.valueOf(res.getOrDefault("isolation_level", "SERIALIZABLE"));
        String state = String.valueOf(res.getOrDefault("state", "ACTIVE"));
        return new QuickTransaction(this, id, iso, state);
    }

    String requireDatabase(String override) {
        String db = (override != null ? override : this.database).trim();
        if (db.isEmpty()) {
            throw new IllegalStateException("quickdb: no database selected; call useDatabase() first");
        }
        return db;
    }

    @SuppressWarnings("unchecked")
    Map<String, Object> request(String method, String path, Object body) {
        Map<String, String> headers = new LinkedHashMap<>();
        String bodyJson = null;
        if (body != null) {
            headers.put("Content-Type", "application/json");
            bodyJson = JsonCodec.stringify(body);
        }
        if (!apiKey.isEmpty()) {
            headers.put("X-API-Key", apiKey);
        } else if (!token.isEmpty()) {
            headers.put("Authorization", "Bearer " + token);
        }

        ResponseData resp = transport.send(method, baseUrl + path, headers, bodyJson, timeout);
        if (resp.statusCode() >= 400) {
            String code = "";
            String message = resp.body();
            try {
                Map<String, Object> errMap = JsonCodec.parseObject(resp.body());
                Object errObj = errMap.get("error");
                if (errObj instanceof Map<?, ?> detail) {
                    code = detail.get("code") == null ? "" : String.valueOf(detail.get("code"));
                    if (detail.get("message") != null) {
                        message = String.valueOf(detail.get("message"));
                    }
                }
            } catch (Exception ignored) {
            }
            throw new QuickException(resp.statusCode(), code, message);
        }

        if (resp.body() == null || resp.body().isBlank()) {
            return Map.of();
        }
        return JsonCodec.parseObject(resp.body());
    }

    private static String enc(String val) {
        return URLEncoder.encode(val, StandardCharsets.UTF_8).replace("+", "%20");
    }
}
