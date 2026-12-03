package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// The one-off commands of the app, each a Named command of its kith.yaml:
// they read their secrets as serve does and end by themselves.

// migrations are the app's schema, in order; each is safe to apply again.
var migrations = []struct{ name, sql string }{
	{"001_notes", `CREATE TABLE IF NOT EXISTS notes (
		id bigserial PRIMARY KEY,
		body text NOT NULL,
		machine text NOT NULL,
		config text NOT NULL,
		created_at timestamptz NOT NULL DEFAULT now())`},
	{"002_notes_created_at", `CREATE INDEX IF NOT EXISTS notes_created_at ON notes (created_at)`},
}

func migrate() error {
	a := loadApp()
	ctx := context.Background()
	conn, err := a.connect(ctx)
	if err != nil {
		return err
	}
	defer conn.Close(ctx)
	fmt.Printf("migrating %s (config %s)\n", database(conn), orNone(a.config))
	for _, m := range migrations {
		fmt.Printf("  %-22s ", m.name)
		time.Sleep(300 * time.Millisecond)
		if _, err := conn.Exec(ctx, m.sql); err != nil {
			fmt.Println("failed")
			return err
		}
		fmt.Println("ok")
	}
	fmt.Println("schema up to date")
	return nil
}

func seed() error {
	a := loadApp()
	ctx := context.Background()
	conn, err := a.connect(ctx)
	if err != nil {
		return err
	}
	defer conn.Close(ctx)
	samples := []string{
		"Welcome to shop: seeded from " + a.machine,
		"Notes written on a dev machine show on every dev machine",
		"Secrets reach this app through kith run",
	}
	for _, body := range samples {
		if _, err := conn.Exec(ctx, "INSERT INTO notes (body, machine, config) VALUES ($1, $2, $3)", body, a.machine, a.config); err != nil {
			return err
		}
		fmt.Printf("  + %s\n", body)
	}
	fmt.Printf("seeded %d notes into %s\n", len(samples), database(conn))
	return nil
}

// database names the database conn is connected to.
func database(conn *pgx.Conn) string {
	var db string
	if err := conn.QueryRow(context.Background(), "SELECT current_database()").Scan(&db); err != nil {
		return "the database"
	}
	return db
}

// backup exports the notes, "uploading" them with the service account kith
// writes at path as a Secret file for as long as the command runs.
func backup(path string) error {
	a := loadApp()
	fi, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("no service account at %s: %w", path, err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var sa struct {
		Email string `json:"client_email"`
	}
	if err := json.Unmarshal(raw, &sa); err != nil || sa.Email == "" {
		return fmt.Errorf("%s is not a service account: it needs client_email", path)
	}
	abs, _ := filepath.Abs(path)
	fmt.Printf("service account %s\n  from %s (%s, written by kith for this run)\n", sa.Email, abs, fi.Mode().Perm())

	ctx := context.Background()
	conn, err := a.connect(ctx)
	if err != nil {
		return err
	}
	defer conn.Close(ctx)
	var n int
	if err := conn.QueryRow(ctx, "SELECT count(*) FROM notes").Scan(&n); err != nil {
		return err
	}
	dir := "/root/backups"
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	out := filepath.Join(dir, fmt.Sprintf("notes-%s-%s.json", orNone(a.config), time.Now().Format("20060102-150405")))
	rows, err := conn.Query(ctx, "SELECT id, body, machine, config, created_at FROM notes ORDER BY id")
	if err != nil {
		return err
	}
	notes, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (note, error) {
		var n note
		err := row.Scan(&n.ID, &n.Body, &n.Machine, &n.Config, &n.Created)
		return n, err
	})
	if err != nil {
		return err
	}
	data, _ := json.MarshalIndent(notes, "", "  ")
	if err := os.WriteFile(out, data, 0o600); err != nil {
		return err
	}
	// Slow enough to look at the Secret file, or stop the command with x,
	// while it runs.
	fmt.Printf("uploading %d notes to gs://shop-sandbox-backups/ ", n)
	for range 10 {
		time.Sleep(time.Second)
		fmt.Print("▮")
	}
	fmt.Printf(" done\nbackup kept at %s\n", out)
	return nil
}

// deploy pretends to release the app: it checks what production needs, in
// the Config it runs with.
func deploy() error {
	a := loadApp()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	fmt.Printf("deploying shop to %s from %s\n", orNone(a.environment), a.machine)
	ok := true
	for _, c := range []check{a.checkDB(ctx), a.checkPayments(ctx), a.checkSession()} {
		mark := "✓"
		if !c.OK {
			mark, ok = "✗", false
		}
		fmt.Printf("  %s %-9s %s\n", mark, c.Name, c.Detail)
	}
	if !ok {
		return fmt.Errorf("not deployed: fix what is marked ✗ first")
	}
	release := time.Now().Format("2006.01.02-1504")
	for _, step := range []string{"building release " + release, "uploading", "switching traffic"} {
		fmt.Printf("  … %s", step)
		time.Sleep(time.Second)
		fmt.Println(strings.Repeat(" ", 2) + "ok")
	}
	fmt.Printf("released %s (a sandbox: nothing really shipped)\n", release)
	return nil
}
