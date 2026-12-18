package main

import (
	"context"
	"fmt"
	"log"
	"time"

	quickdb "github.com/quickdb/quick-db/sdk/golang"
)

func main() {
	ctx := context.Background()
	client := quickdb.NewClient(quickdb.Config{
		BaseURL: "http://127.0.0.1:7070",
		Timeout: 10 * time.Second,
	})

	health, err := client.Health(ctx)
	if err != nil {
		log.Fatalf("health check failed: %v", err)
	}
	fmt.Printf("Connected to QuickDB %s (status=%s)\n", health.Version, health.Status)

	if _, err := client.CreateDatabase(ctx, "example_go"); err != nil {
		log.Printf("create database: %v", err)
	}
	client.UseDatabase("example_go")

	if _, err := client.Query(ctx, "CREATE TABLE IF NOT EXISTS users (id INT PRIMARY KEY, name TEXT NOT NULL);"); err != nil {
		log.Fatalf("create table: %v", err)
	}
	if _, err := client.Query(ctx, "INSERT INTO users (id, name) VALUES (1, 'Ada Lovelace');"); err != nil {
		log.Printf("insert: %v", err)
	}

	res, err := client.Query(ctx, "SELECT id, name FROM users WHERE id = 1;")
	if err != nil {
		log.Fatalf("select: %v", err)
	}
	fmt.Printf("Columns: %v | Rows: %v | Plan: %s\n", res.Columns, res.Rows, res.Plan)
}
