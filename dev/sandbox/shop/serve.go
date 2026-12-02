package main

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/fs"
	"log"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

//go:embed web
var web embed.FS

// app is what the notes app was started with. It never re-reads it.
type app struct {
	machine, project, config, environment string
	banner, bannerErr                     string
	dbURL, sessionSecret                  string
	paymentsURL, paymentsKey              string
	started                               time.Time
}

func loadApp() app {
	host, _ := os.Hostname()
	a := app{
		machine:       host,
		project:       os.Getenv("KITH_PROJECT"),
		config:        os.Getenv("KITH_CONFIG"),
		environment:   os.Getenv("KITH_ENVIRONMENT"),
		dbURL:         os.Getenv("DATABASE_URL"),
		sessionSecret: os.Getenv("SESSION_SECRET"),
		paymentsURL:   os.Getenv("PAYMENTS_URL"),
		paymentsKey:   os.Getenv("PAYMENTS_API_KEY"),
		started:       time.Now(),
	}
	if a.paymentsURL == "" {
		a.paymentsURL = "http://payments:8090"
	}
	a.banner, a.bannerErr = readBanner(os.Getenv("KITH_MOUNT"))
	return a
}

// readBanner takes PUBLIC_BANNER from the file kith mounts for the command,
// the way a frontend build reads its public config.
func readBanner(mount string) (string, string) {
	if mount == "" {
		return "", "KITH_MOUNT is not set: run with `kith run serve` (mount: json)"
	}
	b, err := os.ReadFile(mount)
	if err != nil {
		return "", err.Error()
	}
	var vars map[string]string
	if err := json.Unmarshal(b, &vars); err != nil {
		return "", "KITH_MOUNT: " + err.Error()
	}
	banner, ok := vars["PUBLIC_BANNER"]
	if !ok {
		return "", "PUBLIC_BANNER is not in the Config"
	}
	return banner, ""
}

func serve(addr string) error {
	a := loadApp()
	static, err := fs.Sub(web, "web")
	if err != nil {
		return err
	}
	mux := http.NewServeMux()
	mux.Handle("GET /", http.FileServerFS(static))
	mux.HandleFunc("GET /api/status", a.status)
	mux.HandleFunc("GET /api/notes", a.listNotes)
	mux.HandleFunc("POST /api/notes", a.addNote)
	mux.HandleFunc("DELETE /api/notes/{id}", a.deleteNote)
	log.Printf("shop: serving project %s, config %s (environment %s) on %s",
		orNone(a.project), orNone(a.config), orNone(a.environment), addr)
	return http.ListenAndServe(addr, mux)
}

func orNone(s string) string {
	if s == "" {
		return "(none)"
	}
	return s
}

type check struct {
	Name   string `json:"name"`
	OK     bool   `json:"ok"`
	Detail string `json:"detail"`
}

func (a app) status(w http.ResponseWriter, r *http.Request) {
	visitor, returning := a.visitor(w, r)
	writeJSON(w, http.StatusOK, map[string]any{
		"machine":     a.machine,
		"project":     a.project,
		"config":      a.config,
		"environment": a.environment,
		"banner":      a.banner,
		"bannerError": a.bannerErr,
		"started":     a.started.Format(time.RFC3339),
		"visitor":     map[string]any{"id": visitor, "returning": returning},
		"checks":      []check{a.checkDB(r.Context()), a.checkPayments(r.Context()), a.checkSession()},
	})
}

// connect opens a new connection for each request, so a changed database
// password shows on the next request rather than when a pool recycles.
func (a app) connect(ctx context.Context) (*pgx.Conn, error) {
	if a.dbURL == "" {
		return nil, fmt.Errorf("DATABASE_URL is not set")
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	conn, err := pgx.Connect(ctx, a.dbURL)
	if err != nil {
		return nil, err
	}
	_, err = conn.Exec(ctx, `CREATE TABLE IF NOT EXISTS notes (
		id bigserial PRIMARY KEY,
		body text NOT NULL,
		machine text NOT NULL,
		config text NOT NULL,
		created_at timestamptz NOT NULL DEFAULT now())`)
	if err != nil {
		conn.Close(context.Background())
		return nil, err
	}
	return conn, nil
}

func (a app) checkDB(ctx context.Context) check {
	c := check{Name: "database"}
	conn, err := a.connect(ctx)
	if err != nil {
		c.Detail = err.Error()
		return c
	}
	defer conn.Close(context.Background())
	var user, db string
	if err := conn.QueryRow(ctx, "SELECT current_user, current_database()").Scan(&user, &db); err != nil {
		c.Detail = err.Error()
		return c
	}
	c.OK, c.Detail = true, fmt.Sprintf("connected to %s as %s", db, user)
	return c
}

func (a app) checkPayments(ctx context.Context) check {
	c := check{Name: "payments"}
	if a.paymentsKey == "" {
		c.Detail = "PAYMENTS_API_KEY is not set"
		return c
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, a.paymentsURL+"/v1/ping", nil)
	if err != nil {
		c.Detail = err.Error()
		return c
	}
	req.Header.Set("Authorization", "Bearer "+a.paymentsKey)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		c.Detail = err.Error()
		return c
	}
	defer res.Body.Close()
	var body struct{ Account, Error string }
	_ = json.NewDecoder(res.Body).Decode(&body)
	if res.StatusCode != http.StatusOK {
		c.Detail = fmt.Sprintf("%s: %s (key %s)", res.Status, body.Error, mask(a.paymentsKey))
		return c
	}
	c.OK, c.Detail = true, fmt.Sprintf("account %s (key %s)", body.Account, mask(a.paymentsKey))
	return c
}

func (a app) checkSession() check {
	c := check{Name: "session"}
	switch {
	case a.sessionSecret == "":
		c.Detail = "SESSION_SECRET is not set"
	case len(a.sessionSecret) < 16:
		c.Detail = "SESSION_SECRET is shorter than 16 characters"
	default:
		c.OK, c.Detail = true, "cookies signed with SESSION_SECRET"
	}
	return c
}

// visitor reads the signed visitor cookie, or hands out a new one. A cookie
// signed with another SESSION_SECRET is not recognized: changing the secret
// logs everyone out.
func (a app) visitor(w http.ResponseWriter, r *http.Request) (string, bool) {
	if ck, err := r.Cookie("shop_visitor"); err == nil {
		if id, sig, ok := strings.Cut(ck.Value, "."); ok && hmac.Equal([]byte(sig), []byte(a.sign(id))) {
			return id, true
		}
	}
	buf := make([]byte, 4)
	_, _ = rand.Read(buf)
	id := hex.EncodeToString(buf)
	http.SetCookie(w, &http.Cookie{Name: "shop_visitor", Value: id + "." + a.sign(id), Path: "/", HttpOnly: true})
	return id, false
}

func (a app) sign(id string) string {
	m := hmac.New(sha256.New, []byte(a.sessionSecret))
	m.Write([]byte(id))
	return hex.EncodeToString(m.Sum(nil))
}

type note struct {
	ID      int64     `json:"id"`
	Body    string    `json:"body"`
	Machine string    `json:"machine"`
	Config  string    `json:"config"`
	Created time.Time `json:"created"`
}

func (a app) listNotes(w http.ResponseWriter, r *http.Request) {
	conn, err := a.connect(r.Context())
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": err.Error()})
		return
	}
	defer conn.Close(context.Background())
	rows, err := conn.Query(r.Context(), "SELECT id, body, machine, config, created_at FROM notes ORDER BY id DESC LIMIT 50")
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	notes, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (note, error) {
		var n note
		err := row.Scan(&n.ID, &n.Body, &n.Machine, &n.Config, &n.Created)
		return n, err
	})
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	if notes == nil {
		notes = []note{}
	}
	writeJSON(w, http.StatusOK, notes)
}

func (a app) addNote(w http.ResponseWriter, r *http.Request) {
	var in struct{ Body string }
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil || strings.TrimSpace(in.Body) == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "a note needs a body"})
		return
	}
	conn, err := a.connect(r.Context())
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": err.Error()})
		return
	}
	defer conn.Close(context.Background())
	_, err = conn.Exec(r.Context(), "INSERT INTO notes (body, machine, config) VALUES ($1, $2, $3)",
		strings.TrimSpace(in.Body), a.machine, a.config)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusCreated, map[string]string{})
}

func (a app) deleteNote(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad note id"})
		return
	}
	conn, err := a.connect(r.Context())
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": err.Error()})
		return
	}
	defer conn.Close(context.Background())
	if _, err := conn.Exec(r.Context(), "DELETE FROM notes WHERE id = $1", id); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{})
}
