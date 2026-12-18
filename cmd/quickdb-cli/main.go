package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

func main() {
	baseURL := flag.String("url", "http://127.0.0.1:7070", "QuickDB server base URL")
	flag.Parse()

	args := flag.Args()
	if len(args) == 0 {
		printUsage()
		os.Exit(1)
	}

	client := &http.Client{Timeout: 10 * time.Second}
	base := strings.TrimRight(*baseURL, "/")

	var method, path string
	var body any

	switch args[0] {
	case "health":
		method, path = http.MethodGet, "/healthz"
	case "db-list":
		method, path = http.MethodGet, "/api/v1/databases"
	case "db-create":
		requireArgs(args, 2, "db-create <db>")
		method, path = http.MethodPost, "/api/v1/databases"
		body = map[string]string{"name": args[1]}
	case "db-drop":
		requireArgs(args, 2, "db-drop <db>")
		method, path = http.MethodDelete, "/api/v1/databases/"+url.PathEscape(args[1])
	case "table-list":
		requireArgs(args, 2, "table-list <db>")
		method, path = http.MethodGet, "/api/v1/databases/"+url.PathEscape(args[1])+"/tables"
	case "table-create":
		requireArgs(args, 3, "table-create <db> <table>")
		method, path = http.MethodPost, "/api/v1/databases/"+url.PathEscape(args[1])+"/tables"
		body = map[string]string{"name": args[2]}
	case "table-drop":
		requireArgs(args, 3, "table-drop <db> <table>")
		method, path = http.MethodDelete, "/api/v1/databases/"+url.PathEscape(args[1])+"/tables/"+url.PathEscape(args[2])
	case "insert":
		requireArgs(args, 5, "insert <db> <table> <key> <json_value>")
		method, path = http.MethodPost, fmt.Sprintf("/api/v1/databases/%s/tables/%s/records", url.PathEscape(args[1]), url.PathEscape(args[2]))
		body = map[string]any{"key": args[3], "value": rawOrString(args[4])}
	case "get":
		requireArgs(args, 4, "get <db> <table> <key>")
		method, path = http.MethodGet, fmt.Sprintf("/api/v1/databases/%s/tables/%s/records/%s", url.PathEscape(args[1]), url.PathEscape(args[2]), url.PathEscape(args[3]))
	case "update":
		requireArgs(args, 5, "update <db> <table> <key> <json_value>")
		method, path = http.MethodPut, fmt.Sprintf("/api/v1/databases/%s/tables/%s/records/%s", url.PathEscape(args[1]), url.PathEscape(args[2]), url.PathEscape(args[3]))
		body = map[string]any{"value": rawOrString(args[4])}
	case "delete":
		requireArgs(args, 4, "delete <db> <table> <key>")
		method, path = http.MethodDelete, fmt.Sprintf("/api/v1/databases/%s/tables/%s/records/%s", url.PathEscape(args[1]), url.PathEscape(args[2]), url.PathEscape(args[3]))
	case "scan":
		requireArgs(args, 3, "scan <db> <table>")
		method, path = http.MethodGet, fmt.Sprintf("/api/v1/databases/%s/tables/%s/records", url.PathEscape(args[1]), url.PathEscape(args[2]))
	case "sql":
		if len(args) == 2 {
			method, path = http.MethodPost, "/api/v1/query"
			body = map[string]string{"sql": args[1]}
		} else {
			requireArgs(args, 3, "sql <db> <query>")
			method, path = http.MethodPost, fmt.Sprintf("/api/v1/databases/%s/query", url.PathEscape(args[1]))
			body = map[string]string{"sql": args[2]}
		}
	case "sql-params":
		requireArgs(args, 4, "sql-params <db> <json_params_array> <query>")
		var params []any
		if err := json.Unmarshal([]byte(args[2]), &params); err != nil {
			fmt.Fprintf(os.Stderr, "invalid params JSON array: %v\n", err)
			os.Exit(1)
		}
		method, path = http.MethodPost, fmt.Sprintf("/api/v1/databases/%s/query", url.PathEscape(args[1]))
		body = map[string]any{"sql": args[3], "params": params}
	case "replication-status":
		method, path = http.MethodGet, "/api/v1/replication/status"
	case "replication-promote":
		method, path = http.MethodPost, "/api/v1/replication/promote"
	case "index-list":
		requireArgs(args, 3, "index-list <db> <table>")
		method, path = http.MethodGet, fmt.Sprintf("/api/v1/databases/%s/tables/%s/indexes", url.PathEscape(args[1]), url.PathEscape(args[2]))
	case "checkpoint":
		method, path = http.MethodPost, "/api/v1/admin/checkpoint"
	case "integrity":
		method, path = http.MethodGet, "/api/v1/admin/integrity"
	default:
		printUsage()
		os.Exit(1)
	}

	var reqBody io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			fmt.Fprintf(os.Stderr, "marshal error: %v\n", err)
			os.Exit(1)
		}
		reqBody = bytes.NewReader(b)
	}

	req, err := http.NewRequest(method, base+path, reqBody)
	if err != nil {
		fmt.Fprintf(os.Stderr, "request error: %v\n", err)
		os.Exit(1)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	resp, err := client.Do(req)
	if err != nil {
		fmt.Fprintf(os.Stderr, "connection error: %v\n", err)
		os.Exit(1)
	}
	defer resp.Body.Close()

	respBytes, _ := io.ReadAll(resp.Body)
	var pretty bytes.Buffer
	if json.Indent(&pretty, respBytes, "", "  ") == nil {
		fmt.Println(pretty.String())
	} else {
		fmt.Println(string(respBytes))
	}
	if resp.StatusCode >= 400 {
		os.Exit(1)
	}
}

func rawOrString(s string) json.RawMessage {
	if json.Valid([]byte(s)) {
		return json.RawMessage(s)
	}
	b, _ := json.Marshal(s)
	return json.RawMessage(b)
}

func requireArgs(args []string, count int, usage string) {
	if len(args) < count {
		fmt.Fprintf(os.Stderr, "usage: quickdb-cli %s\n", usage)
		os.Exit(1)
	}
}

func printUsage() {
	fmt.Println(`QuickDB CLI (Phase 2)
Usage: quickdb-cli [-url http://127.0.0.1:7070] <command> [args...]

Commands:
  health
  db-list
  db-create <db>
  db-drop <db>
  table-list <db>
  table-create <db> <table>
  table-drop <db> <table>
  insert <db> <table> <key> <json_or_string>
  get <db> <table> <key>
  update <db> <table> <key> <json_or_string>
  delete <db> <table> <key>
  scan <db> <table>
  sql [db] <query>
  sql-params <db> <json_params_array> <query>
  index-list <db> <table>
  replication-status
  replication-promote
  checkpoint
  integrity`)
}
