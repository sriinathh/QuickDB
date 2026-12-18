import test from "node:test";
import assert from "node:assert/strict";
import { QuickClient, QuickError, QuickTimeoutError } from "../src/index.ts";

test("QuickClient handles auth, database selection, CRUD, SQL, and transactions", async () => {
  const requests: Array<{ method: string; url: string; headers: Headers; body: string | null }> = [];
  const store = new Map<string, unknown>();

  const mockFetch: typeof fetch = async (input, init) => {
    const url = typeof input === "string" ? input : input.toString();
    const method = init?.method ?? "GET";
    const headers = new Headers(init?.headers);
    const body = typeof init?.body === "string" ? init.body : null;
    requests.push({ method, url, headers, body });

    if (url.endsWith("/api/v1/auth/login") && method === "POST") {
      return new Response(
        JSON.stringify({
          token: "tok_abc",
          token_type: "Bearer",
          username: "dev",
          role: "developer",
          allowed_databases: ["app"],
        }),
        { status: 200 },
      );
    }
    if (url.endsWith("/api/v1/databases/app/tables/users/records") && method === "POST") {
      const parsed = JSON.parse(body!);
      store.set(parsed.key, parsed.value);
      return new Response(
        JSON.stringify({ database: "app", table: "users", key: parsed.key, value: parsed.value, lsn: 10, updated_at: "2026-12-01T00:00:00Z" }),
        { status: 201 },
      );
    }
    if (url.endsWith("/api/v1/databases/app/tables/users/records/u1") && method === "GET") {
      if (!store.has("u1")) {
        return new Response(JSON.stringify({ error: { code: "NOT_FOUND", message: "key u1 not found" } }), { status: 404 });
      }
      return new Response(
        JSON.stringify({ database: "app", table: "users", key: "u1", value: store.get("u1"), lsn: 10, updated_at: "2026-12-01T00:00:00Z" }),
        { status: 200 },
      );
    }
    if (url.endsWith("/api/v1/databases/app/tables/users/records/u1") && method === "PUT") {
      const parsed = JSON.parse(body!);
      store.set("u1", parsed.value);
      return new Response(
        JSON.stringify({ database: "app", table: "users", key: "u1", value: parsed.value, lsn: 11, updated_at: "2026-12-01T00:00:01Z" }),
        { status: 200 },
      );
    }
    if (url.endsWith("/api/v1/databases/app/tables/users/records/u1") && method === "DELETE") {
      store.delete("u1");
      return new Response(JSON.stringify({ status: "deleted" }), { status: 200 });
    }
    if (url.endsWith("/api/v1/databases/app/query") && method === "POST") {
      const parsed = JSON.parse(body!);
      return new Response(
        JSON.stringify({
          columns: ["id", "name"],
          rows: [[parsed.params?.[0] ?? 1, "Ada"]],
          rows_affected: 1,
          plan: "IndexLookup(pk_users_id)",
          duration_ms: 0.4,
        }),
        { status: 200 },
      );
    }
    if (url.endsWith("/api/v1/prepared") && method === "POST") {
      const parsed = JSON.parse(body!);
      return new Response(JSON.stringify({ id: "prep_1", database: parsed.database, sql: parsed.sql }), { status: 201 });
    }
    if (url.endsWith("/api/v1/prepared/prep_1/execute") && method === "POST") {
      const parsed = JSON.parse(body!);
      return new Response(
        JSON.stringify({ columns: ["id"], rows: [[parsed.params?.[0] ?? 1]], rows_affected: 1, duration_ms: 0.2 }),
        { status: 200 },
      );
    }
    if (url.endsWith("/api/v1/prepared/prep_1") && method === "DELETE") {
      return new Response(JSON.stringify({ status: "closed", id: "prep_1" }), { status: 200 });
    }
    if (url.endsWith("/api/v1/replication/status") && method === "GET") {
      return new Response(JSON.stringify({ role: "primary", applied_lsn: 12, local_last_lsn: 12 }), { status: 200 });
    }
    if (url.endsWith("/api/v1/transactions") && method === "POST") {
      return new Response(
        JSON.stringify({ transaction_id: 7, isolation_level: "SERIALIZABLE", state: "ACTIVE" }),
        { status: 201 },
      );
    }
    if (url.endsWith("/api/v1/transactions/7/commit") && method === "POST") {
      return new Response(
        JSON.stringify({ transaction_id: 7, isolation_level: "SERIALIZABLE", state: "COMMITTED" }),
        { status: 200 },
      );
    }
    return new Response("not found", { status: 404 });
  };

  const client = new QuickClient({ baseUrl: "http://127.0.0.1:7070", fetchImpl: mockFetch });
  const login = await client.login("dev", "pass1234");
  assert.equal(login.token, "tok_abc");

  client.useDatabase("app");
  await client.insert("users", "u1", { name: "Ada" });
  await client.update("users", "u1", { name: "Ada Lovelace" });
  const got = await client.get<{ name: string }>("users", "u1");
  assert.equal(got.value.name, "Ada Lovelace");

  await client.delete("users", "u1");
  await assert.rejects(
    () => client.get("users", "u1"),
    (err: unknown) => err instanceof QuickError && err.statusCode === 404 && err.code === "NOT_FOUND",
  );

  const res = await client.query("SELECT id, name FROM users WHERE id = $1;", undefined, [42]);
  assert.equal(res.rows_affected, 1);
  assert.equal(res.rows?.[0]?.[0], 42);

  const prep = await client.prepare("SELECT id FROM users WHERE id = $1");
  assert.equal(prep.id, "prep_1");
  const prepRes = await client.executePrepared(prep.id, [99]);
  assert.equal(prepRes.rows?.[0]?.[0], 99);
  await client.closePrepared(prep.id);

  const rep = await client.replicationStatus();
  assert.equal(rep.role, "primary");

  const txn = await client.beginTransaction("SERIALIZABLE");
  await txn.commit();
  assert.equal(txn.state, "COMMITTED");
  assert.equal(requests[1]?.headers.get("Authorization"), "Bearer tok_abc");
});

test("QuickClient enforces request timeout", async () => {
  const slowFetch: typeof fetch = (_input, init) =>
    new Promise((_, reject) => {
      init?.signal?.addEventListener("abort", () => {
        const err = new Error("Aborted");
        err.name = "AbortError";
        reject(err);
      });
    });

  const client = new QuickClient({ timeoutMs: 25, fetchImpl: slowFetch });
  await assert.rejects(() => client.health(), (err: unknown) => err instanceof QuickTimeoutError);
});
