import { QuickClient } from "../src/index.ts";

async function main() {
  const client = new QuickClient({
    baseUrl: "http://127.0.0.1:7070",
    timeoutMs: 10_000,
  });

  const health = await client.health();
  console.log("Connected to QuickDB:", health.version, health.status);

  await client.createDatabase("example_node").catch(() => {});
  client.useDatabase("example_node");

  await client.query("CREATE TABLE IF NOT EXISTS users (id INT PRIMARY KEY, name TEXT NOT NULL);");
  await client.query("INSERT INTO users (id, name) VALUES (1, 'Ada Lovelace');").catch(() => {});

  const res = await client.query("SELECT id, name FROM users WHERE id = 1;");
  console.log("Query Result:", res);
}

main().catch((err) => {
  console.error(err);
  process.exit(1);
});
