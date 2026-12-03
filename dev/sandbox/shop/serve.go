package main

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5"
)

//go:embed web
var web embed.FS

// app is what the notes app was started with. It never re-reads it, but
// for the banner, which `r` reads again from the Mount when run on a
// terminal.
type app struct {
	machine, project, config, environment string
	mount                                 string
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
	a.mount = os.Getenv("KITH_MOUNT")
	banner.set(readBanner(a.mount))
	return a
}

// banner is PUBLIC_BANNER as last read from the Mount.
var banner bannerState

type bannerState struct {
	mu        sync.Mutex
	text, err string
}

func (b *bannerState) set(text, err string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.text, b.err = text, err
}

func (b *bannerState) get() (text, err string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.text, b.err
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
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		if errors.Is(err, syscall.EADDRINUSE) {
			return fmt.Errorf("%s is taken: the app already runs on this machine; stop it first with ./sandbox.sh stop %s", addr, a.machine)
		}
		return err
	}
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
	if !onTerminal() {
		return http.Serve(ln, mux)
	}
	// On a terminal, as `flutter run` does: a few keys while it serves.
	failed := make(chan error, 1)
	go func() { failed <- http.Serve(ln, mux) }()
	return a.console(failed)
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
	text, bannerErr := banner.get()
	writeJSON(w, http.StatusOK, map[string]any{
		"machine":     a.machine,
		"project":     a.project,
		"config":      a.config,
		"environment": a.environment,
		"banner":      text,
		"bannerError": bannerErr,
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
	// The table, so the app works before `migrate` ever ran.
	_, err = conn.Exec(ctx, migrations[0].sql)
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
	log.Printf("shop: note added: %q", strings.TrimSpace(in.Body))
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
	log.Printf("shop: note %d deleted", id)
	writeJSON(w, http.StatusOK, map[string]string{})
}
