package dev.quickdb;

import java.time.Duration;
import java.util.HashMap;
import java.util.List;
import java.util.Map;

public class QuickClientTest {
    public static void main(String[] args) {
        Map<String, Object> store = new HashMap<>();
        String[] seenAuth = new String[1];

        QuickClient.Transport mockTransport = (method, url, headers, body, timeout) -> {
            if (headers.containsKey("Authorization")) {
                seenAuth[0] = headers.get("Authorization");
            }
            if (url.endsWith("/api/v1/auth/login") && "POST".equals(method)) {
                return new QuickClient.ResponseData(200, "{\"token\":\"java_tok_1\",\"token_type\":\"Bearer\",\"username\":\"jdev\",\"role\":\"developer\",\"allowed_databases\":[\"app\"]}");
            }
            if (url.endsWith("/api/v1/databases/app/tables/users/records") && "POST".equals(method)) {
                Map<String, Object> req = JsonCodec.parseObject(body);
                store.put(String.valueOf(req.get("key")), req.get("value"));
                return new QuickClient.ResponseData(201, "{\"database\":\"app\",\"table\":\"users\",\"key\":\"u1\",\"value\":{\"name\":\"Ada\"},\"lsn\":1}");
            }
            if (url.endsWith("/api/v1/databases/app/tables/users/records/u1") && "GET".equals(method)) {
                if (!store.containsKey("u1")) {
                    return new QuickClient.ResponseData(404, "{\"error\":{\"code\":\"NOT_FOUND\",\"message\":\"key u1 not found\"}}");
                }
                return new QuickClient.ResponseData(200, "{\"database\":\"app\",\"table\":\"users\",\"key\":\"u1\",\"value\":" + JsonCodec.stringify(store.get("u1")) + ",\"lsn\":1}");
            }
            if (url.endsWith("/api/v1/databases/app/tables/users/records/u1") && "PUT".equals(method)) {
                Map<String, Object> req = JsonCodec.parseObject(body);
                store.put("u1", req.get("value"));
                return new QuickClient.ResponseData(200, "{\"database\":\"app\",\"table\":\"users\",\"key\":\"u1\",\"value\":" + JsonCodec.stringify(req.get("value")) + ",\"lsn\":2}");
            }
            if (url.endsWith("/api/v1/databases/app/tables/users/records/u1") && "DELETE".equals(method)) {
                store.remove("u1");
                return new QuickClient.ResponseData(200, "{\"status\":\"deleted\"}");
            }
            if (url.endsWith("/api/v1/databases/app/query") && "POST".equals(method)) {
                Map<String, Object> req = JsonCodec.parseObject(body);
                Object idVal = 1L;
                if (req.get("params") instanceof List<?> pList && !pList.isEmpty()) {
                    idVal = pList.get(0);
                }
                return new QuickClient.ResponseData(200, "{\"columns\":[\"id\",\"name\"],\"rows\":[[" + idVal + ",\"Ada\"]],\"rows_affected\":1,\"plan\":\"IndexLookup(pk_users_id)\"}");
            }
            if (url.endsWith("/api/v1/prepared") && "POST".equals(method)) {
                return new QuickClient.ResponseData(201, "{\"id\":\"prep_j_1\",\"database\":\"app\",\"sql\":\"SELECT id FROM users WHERE id = $1\"}");
            }
            if (url.endsWith("/api/v1/prepared/prep_j_1/execute") && "POST".equals(method)) {
                Map<String, Object> req = JsonCodec.parseObject(body);
                List<?> pList = (List<?>) req.get("params");
                return new QuickClient.ResponseData(200, "{\"columns\":[\"id\"],\"rows\":[[" + pList.get(0) + "]],\"rows_affected\":1}");
            }
            if (url.endsWith("/api/v1/prepared/prep_j_1") && "DELETE".equals(method)) {
                return new QuickClient.ResponseData(200, "{\"status\":\"closed\"}");
            }
            if (url.endsWith("/api/v1/replication/status") && "GET".equals(method)) {
                return new QuickClient.ResponseData(200, "{\"role\":\"primary\",\"applied_lsn\":15,\"local_last_lsn\":15}");
            }
            if (url.endsWith("/api/v1/transactions") && "POST".equals(method)) {
                return new QuickClient.ResponseData(201, "{\"transaction_id\":12,\"isolation_level\":\"SERIALIZABLE\",\"state\":\"ACTIVE\"}");
            }
            if (url.endsWith("/api/v1/transactions/12/commit") && "POST".equals(method)) {
                return new QuickClient.ResponseData(200, "{\"transaction_id\":12,\"isolation_level\":\"SERIALIZABLE\",\"state\":\"COMMITTED\"}");
            }
            return new QuickClient.ResponseData(404, "{\"error\":{\"code\":\"NOT_FOUND\",\"message\":\"not found\"}}");
        };

        QuickClient client = new QuickClient("http://127.0.0.1:7070", "", "", "", Duration.ofSeconds(5), mockTransport);
        Map<String, Object> login = client.login("jdev", "Pass#1234");
        assertEq("java_tok_1", login.get("token"));

        client.useDatabase("app");
        client.insert("users", "u1", Map.of("name", "Ada"));
        client.update("users", "u1", Map.of("name", "Ada Lovelace"));
        Map<String, Object> rec = client.get("users", "u1");
        @SuppressWarnings("unchecked")
        Map<String, Object> val = (Map<String, Object>) rec.get("value");
        assertEq("Ada Lovelace", val.get("name"));

        client.delete("users", "u1");
        boolean threw404 = false;
        try {
            client.get("users", "u1");
        } catch (QuickException ex) {
            threw404 = ex.getStatusCode() == 404 && "NOT_FOUND".equals(ex.getCode());
        }
        assertEq(true, threw404);

        Map<String, Object> q = client.query("SELECT id, name FROM users WHERE id = $1;", null, List.of(42L));
        assertEq(1L, q.get("rows_affected"));

        Map<String, Object> prep = client.prepare("SELECT id FROM users WHERE id = $1", null);
        assertEq("prep_j_1", prep.get("id"));
        Map<String, Object> prepRes = client.executePrepared("prep_j_1", List.of(88L));
        assertEq(1L, prepRes.get("rows_affected"));
        client.closePrepared("prep_j_1");

        Map<String, Object> rep = client.replicationStatus();
        assertEq("primary", rep.get("role"));

        try (QuickTransaction txn = client.beginTransaction("SERIALIZABLE")) {
            txn.commit();
            assertEq("COMMITTED", txn.getState());
        }
        assertEq("Bearer java_tok_1", seenAuth[0]);
        System.out.println("Java SDK tests passed!");
    }

    private static void assertEq(Object expected, Object actual) {
        if (expected == null ? actual != null : !expected.equals(actual)) {
            throw new AssertionError("Expected " + expected + " but got " + actual);
        }
    }
}
