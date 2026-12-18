# QuickDB Official Node.js / TypeScript SDK

## Installation

```bash
npm install quickdb
```

## Quick Start

```ts
import { QuickClient } from "quickdb";

const client = new QuickClient({
  baseUrl: "http://127.0.0.1:7070",
  database: "app",
  apiKey: "quickdb_live_...",
  timeoutMs: 10_000,
});

const result = await client.query("SELECT id, name FROM users WHERE id = 1;");
```

## Run Tests

```bash
npm test
```
