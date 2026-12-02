//go:build darwin || linux

package notes

import (
	"os"
	"path/filepath"
	"testing"
)

func TestPullRequestStoreSharesLedgerLocking(t *testing.T) {
	t.Parallel()

	store, _ := newPullRequestTestStore(t)
	lines := diffLines{"main.go": {"one", "two"}}
	anchored := store.WithLines(lines.lookup)
	mustAdd(t, anchored, AddInput{File: "main.go", Line: 1, Body: "saved", Author: AuthorUser})
	before, err := os.ReadFile(store.ledgerPath)
	if err != nil {
		t.Fatal(err)
	}

	if err := os.MkdirAll(filepath.Dir(store.lockPath), 0o700); err != nil {
		t.Fatal(err)
	}
	lock, err := acquireLock(store.lockPath)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()

	if _, err := anchored.Add(AddInput{File: "main.go", Line: 2, Body: "blocked", Author: AuthorUser}); errorCode(err) != "busy" {
		t.Fatalf("Add error = %v, want busy", err)
	}
	if _, err := anchored.Sync(); errorCode(err) != "busy" {
		t.Fatalf("Sync error = %v, want busy", err)
	}
	after, err := os.ReadFile(store.ledgerPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != string(before) {
		t.Fatal("busy ledger changed")
	}
}
