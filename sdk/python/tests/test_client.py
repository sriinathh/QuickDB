import json
import sys
import unittest
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parents[1]))

from quickdb import QuickClient, QuickError, QuickTimeoutError


class QuickPythonSDKTests(unittest.TestCase):
    def test_auth_crud_sql_and_transactions(self) -> None:
        store = {}
        seen_headers = []

        def transport(method: str, url: str, headers, body, timeout: float):
            seen_headers.append((method, url, dict(headers)))
            if url.endswith("/api/v1/auth/login") and method == "POST":
                return 200, json.dumps({
                    "token": "py_tok_123",
                    "token_type": "Bearer",
                    "username": "pyuser",
                    "role": "developer",
                    "allowed_databases": ["app"],
                }).encode("utf-8")
            if url.endswith("/api/v1/databases/app/tables/users/records") and method == "POST":
                data = json.loads(body.decode("utf-8"))
                store[data["key"]] = data["value"]
                return 201, json.dumps({
                    "database": "app",
                    "table": "users",
                    "key": data["key"],
                    "value": data["value"],
                    "lsn": 5,
                    "updated_at": "2026-12-01T00:00:00Z",
                }).encode("utf-8")
            if url.endswith("/api/v1/databases/app/tables/users/records/u1") and method == "GET":
                if "u1" not in store:
                    return 404, json.dumps({"error": {"code": "NOT_FOUND", "message": "key u1 not found"}}).encode("utf-8")
                return 200, json.dumps({
                    "database": "app",
                    "table": "users",
                    "key": "u1",
                    "value": store["u1"],
                    "lsn": 5,
                    "updated_at": "2026-12-01T00:00:00Z",
                }).encode("utf-8")
            if url.endswith("/api/v1/databases/app/tables/users/records/u1") and method == "PUT":
                data = json.loads(body.decode("utf-8"))
                store["u1"] = data["value"]
                return 200, json.dumps({
                    "database": "app",
                    "table": "users",
                    "key": "u1",
                    "value": data["value"],
                    "lsn": 6,
                    "updated_at": "2026-12-01T00:00:01Z",
                }).encode("utf-8")
            if url.endswith("/api/v1/databases/app/tables/users/records/u1") and method == "DELETE":
                store.pop("u1", None)
                return 200, json.dumps({"status": "deleted"}).encode("utf-8")
            if url.endswith("/api/v1/databases/app/query") and method == "POST":
                data = json.loads(body.decode("utf-8"))
                param0 = data.get("params", [1])[0] if data.get("params") else 1
                return 200, json.dumps({
                    "columns": ["id", "name"],
                    "rows": [[param0, "Ada"]],
                    "rows_affected": 1,
                    "plan": "IndexLookup(pk_users_id)",
                    "duration_ms": 0.3,
                }).encode("utf-8")
            if url.endswith("/api/v1/prepared") and method == "POST":
                data = json.loads(body.decode("utf-8"))
                return 201, json.dumps({
                    "id": "prep_py_1",
                    "database": data.get("database", ""),
                    "sql": data["sql"],
                }).encode("utf-8")
            if url.endswith("/api/v1/prepared/prep_py_1/execute") and method == "POST":
                data = json.loads(body.decode("utf-8"))
                return 200, json.dumps({
                    "columns": ["id"],
                    "rows": [[data["params"][0]]],
                    "rows_affected": 1,
                    "duration_ms": 0.1,
                }).encode("utf-8")
            if url.endswith("/api/v1/prepared/prep_py_1") and method == "DELETE":
                return 200, json.dumps({"status": "closed"}).encode("utf-8")
            if url.endswith("/api/v1/replication/status") and method == "GET":
                return 200, json.dumps({"role": "primary", "applied_lsn": 8, "local_last_lsn": 8}).encode("utf-8")
            if url.endswith("/api/v1/transactions") and method == "POST":
                return 201, json.dumps({
                    "transaction_id": 9,
                    "isolation_level": "SERIALIZABLE",
                    "state": "ACTIVE",
                }).encode("utf-8")
            if url.endswith("/api/v1/transactions/9/commit") and method == "POST":
                return 200, json.dumps({
                    "transaction_id": 9,
                    "isolation_level": "SERIALIZABLE",
                    "state": "COMMITTED",
                }).encode("utf-8")
            return 404, b'{"error":{"code":"NOT_FOUND","message":"not found"}}'

        client = QuickClient(base_url="http://127.0.0.1:7070", timeout=5.0, transport=transport)
        login = client.login("pyuser", "Secret#123")
        self.assertEqual(login.token, "py_tok_123")

        client.use_database("app")
        client.insert("users", "u1", {"name": "Ada"})
        client.update("users", "u1", {"name": "Ada Lovelace"})
        rec = client.get("users", "u1")
        self.assertEqual(rec.value["name"], "Ada Lovelace")

        client.delete("users", "u1")
        with self.assertRaises(QuickError) as ctx:
            client.get("users", "u1")
        self.assertEqual(ctx.exception.status_code, 404)
        self.assertEqual(ctx.exception.code, "NOT_FOUND")

        res = client.query("SELECT id, name FROM users WHERE id = $1;", params=[42])
        self.assertEqual(res.rows_affected, 1)
        self.assertEqual(res.rows[0][0], 42)

        prep = client.prepare("SELECT id FROM users WHERE id = $1;")
        self.assertEqual(prep.id, "prep_py_1")
        prep_res = client.execute_prepared(prep.id, [77])
        self.assertEqual(prep_res.rows[0][0], 77)
        client.close_prepared(prep.id)

        rep = client.replication_status()
        self.assertEqual(rep["role"], "primary")

        with client.begin_transaction("SERIALIZABLE") as txn:
            self.assertEqual(txn.transaction_id, 9)
        self.assertEqual(txn.state, "COMMITTED")
        self.assertEqual(seen_headers[1][2]["Authorization"], "Bearer py_tok_123")

    def test_timeout_error_mapping(self) -> None:
        def timeout_transport(method: str, url: str, headers, body, timeout: float):
            raise QuickTimeoutError(timeout)

        client = QuickClient(timeout=0.5, transport=timeout_transport)
        with self.assertRaises(QuickTimeoutError):
            client.health()


if __name__ == "__main__":
    unittest.main()
