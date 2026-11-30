// Package proc asks the OS about processes. kith names what it leaves on
// disk for a run (Mounts, the ledger of Secret files) after the run's pid,
// so the next run can tell a live run's files from a dead run's leftovers.
package proc
