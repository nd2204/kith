package main

import (
	"bufio"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"strings"
	"sync"
)

// The fake payments API keeps one API key per account in a text file, one
// "<account> <key>" line each. Rotating an account's key at its source is
// `shop rotate <account>`: the old key stops working at once.

// initialKeys seed a new keys file; `./sandbox.sh demo` puts the same keys
// in kith.
var initialKeys = []account{
	{"dev", "pk_dev_sandbox_1"},
	{"prod", "pk_prod_sandbox_1"},
}

type account struct{ name, key string }

var keysMu sync.Mutex

func keysPath() string {
	if p := os.Getenv("PAYMENTS_KEYS"); p != "" {
		return p
	}
	return "/data/keys"
}

func readKeys(path string) ([]account, error) {
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return initialKeys, writeKeys(path, initialKeys)
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var out []account
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		if name, key, ok := strings.Cut(strings.TrimSpace(sc.Text()), " "); ok {
			out = append(out, account{name, key})
		}
	}
	return out, sc.Err()
}

func writeKeys(path string, accts []account) error {
	var b strings.Builder
	for _, a := range accts {
		fmt.Fprintf(&b, "%s %s\n", a.name, a.key)
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(b.String()), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func servePayments(addr, path string) error {
	keysMu.Lock()
	_, err := readKeys(path)
	keysMu.Unlock()
	if err != nil {
		return err
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/ping", func(w http.ResponseWriter, r *http.Request) {
		key, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		keysMu.Lock()
		accts, err := readKeys(path)
		keysMu.Unlock()
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		for _, a := range accts {
			if key != "" && a.key == key {
				writeJSON(w, http.StatusOK, map[string]string{"account": a.name})
				return
			}
		}
		log.Printf("refused key %q", mask(key))
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "invalid API key"})
	})
	log.Printf("payments: listening on %s, keys in %s", addr, path)
	return http.ListenAndServe(addr, mux)
}

func rotate(path, name string) error {
	keysMu.Lock()
	defer keysMu.Unlock()
	accts, err := readKeys(path)
	if err != nil {
		return err
	}
	buf := make([]byte, 6)
	if _, err := rand.Read(buf); err != nil {
		return err
	}
	key := fmt.Sprintf("pk_%s_%s", name, hex.EncodeToString(buf))
	found := false
	for i := range accts {
		if accts[i].name == name {
			accts[i].key, found = key, true
		}
	}
	if !found {
		return fmt.Errorf("no account %q; accounts: %s", name, names(accts))
	}
	if err := writeKeys(path, accts); err != nil {
		return err
	}
	fmt.Println(key)
	return nil
}

func names(accts []account) string {
	var ns []string
	for _, a := range accts {
		ns = append(ns, a.name)
	}
	return strings.Join(ns, ", ")
}

// mask keeps the start of a key, enough to tell keys apart in a log.
func mask(key string) string {
	if len(key) <= 8 {
		return key
	}
	return key[:8] + "…"
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}
