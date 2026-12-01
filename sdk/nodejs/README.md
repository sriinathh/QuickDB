# SONA DB Official Node.js / TypeScript SDK

## Installation

```bash
npm install sona-db
```

## Quick Start

```ts
import { SonaClient } from "sona-db";

const client = new SonaClient({
  baseUrl: "http://127.0.0.1:7070",
  database: "app",
  apiKey: "sona_live_...",
  timeoutMs: 10_000,
});

const result = await client.query("SELECT id, name FROM users WHERE id = 1;");
```

## Run Tests

```bash
npm test
```
