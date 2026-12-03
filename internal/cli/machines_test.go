package cli_test

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// machineRow is a row of `machines list --json`.
type machineRow struct {
	Name   string `json:"name"`
	Status string `json:"status"`
	Behind *int   `json:"behind"`
}

func machineRows(t *testing.T, b *box) map[string]machineRow {
	t.Helper()
	var rows []machineRow
	out := b.mustRun(t, "", "machines", "list", "--json")
	if err := json.Unmarshal([]byte(out), &rows); err != nil {
		t.Fatalf("machines list --json: %v\n%s", err, out)
	}
	m := map[string]machineRow{}
	for _, r := range rows {
		m[r.Name] = r
	}
	return m
}

// waitRow waits until b lists the machine name with ok true of its row.
func waitRow(t *testing.T, b *box, name string, ok func(machineRow) bool) machineRow {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		r := machineRows(t, b)[name]
		if ok(r) {
			return r
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s lists %s as %+v", b.hostname, name, r)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func TestMachinesListSaysWhatAnOfflinePeerLacks(t *testing.T) {
	a, b, addrA := pair(t)
	a.mustRun(t, "", "grants", "add", "bravo", "dev")
	b.sync(t, addrA)
	stop := startAgentStoppable(t, b)
	knowsAnAddress(t, a)
	// alpha's Agent syncs with bravo once it knows where it is.
	a.mustRun(t, "", "secrets", "set", "-c", "dev", "B", "1")
	r := waitRow(t, a, "bravo", func(r machineRow) bool { return r.Behind != nil && *r.Behind == 0 })
	if r.Status != "online" {
		t.Errorf("bravo, in sync, has status %q; want online", r.Status)
	}

	stop()
	a.mustRun(t, "", "secrets", "set", "-c", "dev", "C", "1")
	a.mustRun(t, "", "secrets", "set", "-c", "dev", "D", "1")
	r = waitRow(t, a, "bravo", func(r machineRow) bool {
		return r.Behind != nil && *r.Behind == 2 && strings.HasPrefix(r.Status, "offline")
	})
	if !strings.HasSuffix(r.Status, "· 2 behind") {
		t.Errorf("status = %q, want it to say bravo lacks 2 Changes", r.Status)
	}
}
