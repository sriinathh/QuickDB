# QuickDB Studio Dashboard

Web administration console for **QuickDB**, built with React, TypeScript, Vite, Tailwind CSS, Lucide icons, and Recharts.

## Features (All 16 Views Live-Connected)
- Overview Dashboard, Database Explorer, Create Database, Table Explorer
- SQL Query Editor, Query Results (with execution plan badges), Query History
- B+ Tree Index Management
- Users & RBAC Permissions, API Keys, Connection Details
- Real-Time Database Monitoring, Disk Storage Usage, Checkpoint Backup & Restore, Server Configuration, Developer Docs
- Light & Dark themes

## Running Locally

1. Start the QuickDB backend server on port `7070`:
   ```bash
   go run ./cmd/quickdb-server -data-dir ./data -port 7070
   ```
2. Start QuickDB Studio in development mode (with Vite proxy to `127.0.0.1:7070`):
   ```bash
   cd dashboard
   npm install
   npm run dev
   ```
3. Build for production:
   ```bash
   npm run build
   ```
