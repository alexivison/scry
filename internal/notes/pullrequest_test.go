package notes

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func testPullRequest() PullRequest {
	return PullRequest{Host: "github.com", Owner: "owner", Repo: "example-app", Number: 123}
}

func mustPullRequestStore(t *testing.T, pr PullRequest, configDir string) *Store {
	t.Helper()
	store, err := NewPullRequestStore(pr, configDir)
	if err != nil {
		t.Fatal(err)
	}
	return store
}

func newPullRequestTestStore(t *testing.T) (*Store, string) {
	t.Helper()
	configDir := t.TempDir()
	return mustPullRequestStore(t, testPullRequest(), configDir), configDir
}

// diffLines stands in for the lines a pull request diff shows, by file.
type diffLines map[string][]string

func (d diffLines) lookup(file string, line int) (string, bool, error) {
	lines := d[file]
	if line < 1 || line > len(lines) {
		return "", false, nil
	}
	return lines[line-1], true, nil
}

func textSum(text string) string {
	sum := sha256.Sum256([]byte(text))
	return "sha256:" + hex.EncodeToString(sum[:])
}

func TestPullRequestStoreLedgerPath(t *testing.T) {
	t.Parallel()

	configDir := t.TempDir()
	store := mustPullRequestStore(t, testPullRequest(), configDir)

	if dir := filepath.Dir(store.ledgerPath); dir != filepath.Join(configDir, "scry", "notes", "v1") {
		t.Fatalf("ledger directory = %q, want the shared notes directory", dir)
	}
	name := filepath.Base(store.ledgerPath)
	if !strings.HasPrefix(name, "pr-") || !strings.HasSuffix(name, ".json") {
		t.Fatalf("ledger name = %q, want pr-<digest>.json", name)
	}
	if store.lockPath != store.ledgerPath+".lock" {
		t.Fatalf("lock path = %q, want next to the ledger", store.lockPath)
	}
	if got := store.PullRequest(); got != "github.com/owner/example-app/pull/123" {
		t.Fatalf("PullRequest() = %q, want canonical identity", got)
	}
	if store.Worktree() != "" {
		t.Fatalf("Worktree() = %q, want empty for a pull request store", store.Worktree())
	}
}

func TestPullRequestIdentityIsCanonical(t *testing.T) {
	t.Parallel()

	configDir := t.TempDir()
	store := mustPullRequestStore(t, testPullRequest(), configDir)
	same := mustPullRequestStore(t, PullRequest{Host: "GitHub.com", Owner: "Owner", Repo: "Example-App", Number: 123}, configDir)
	if same.ledgerPath != store.ledgerPath || same.PullRequest() != store.PullRequest() {
		t.Fatalf("case variants of one pull request got different ledgers: %q vs %q", same.ledgerPath, store.ledgerPath)
	}

	for name, pr := range map[string]PullRequest{
		"number": {Host: "github.com", Owner: "owner", Repo: "example-app", Number: 124},
		"repo":   {Host: "github.com", Owner: "owner", Repo: "other-app", Number: 123},
		"owner":  {Host: "github.com", Owner: "someone", Repo: "example-app", Number: 123},
		"host":   {Host: "github.example.com", Owner: "owner", Repo: "example-app", Number: 123},
	} {
		if other := mustPullRequestStore(t, pr, configDir); other.ledgerPath == store.ledgerPath {
			t.Errorf("different %s shares a ledger", name)
		}
	}
}

func TestPullRequestLedgerNameCannotCollideWithWorktreeLedger(t *testing.T) {
	t.Parallel()

	worktree, _ := newTestStore(t)
	name := strings.TrimSuffix(filepath.Base(worktree.ledgerPath), ".json")
	if _, err := hex.DecodeString(name); err != nil || len(name) != 64 {
		t.Fatalf("worktree ledger name %q is not a bare digest; the pr- prefix no longer separates the namespaces", name)
	}
	store, _ := newPullRequestTestStore(t)
	prName := strings.TrimSuffix(filepath.Base(store.ledgerPath), ".json")
	if _, err := hex.DecodeString(prName); err == nil {
		t.Fatalf("pull request ledger name %q is a bare digest and could collide with a worktree ledger", prName)
	}
}

func TestNewPullRequestStoreRejectsInvalidIdentity(t *testing.T) {
	t.Parallel()

	for name, pr := range map[string]PullRequest{
		"no host":         {Owner: "owner", Repo: "example-app", Number: 1},
		"no owner":        {Host: "github.com", Repo: "example-app", Number: 1},
		"no repo":         {Host: "github.com", Owner: "owner", Number: 1},
		"zero number":     {Host: "github.com", Owner: "owner", Repo: "example-app"},
		"negative number": {Host: "github.com", Owner: "owner", Repo: "example-app", Number: -3},
		"slash in owner":  {Host: "github.com", Owner: "owner/x", Repo: "example-app", Number: 1},
		"slash in repo":   {Host: "github.com", Owner: "owner", Repo: "example/app", Number: 1},
		"space in repo":   {Host: "github.com", Owner: "owner", Repo: "example app", Number: 1},
		"newline in host": {Host: "github.com\n", Owner: "owner", Repo: "example-app", Number: 1},
	} {
		if _, err := NewPullRequestStore(pr, t.TempDir()); errorCode(err) != "invalid_pull_request" {
			t.Errorf("%s: error = %v, want invalid_pull_request", name, err)
		}
	}
}

func TestPullRequestStoreAddListEditResolveRemove(t *testing.T) {
	t.Parallel()

	store, configDir := newPullRequestTestStore(t)
	lines := diffLines{"main.go": {"package main", `import "os"`, "func main() {}"}}
	anchored := store.WithLines(lines.lookup)

	first, err := anchored.Add(AddInput{File: "main.go", Line: 2, Body: "check this import", Author: AuthorUser})
	if err != nil {
		t.Fatal(err)
	}
	second := mustAdd(t, anchored, AddInput{File: "main.go", Line: 3, Body: "second", Author: AuthorUser})
	if first.State != StateOpen || first.Author != AuthorUser || first.File != "main.go" || first.Line != 2 {
		t.Fatalf("added = %#v", first)
	}
	if want := textSum(`import "os"`); first.LineFingerprint != want {
		t.Fatalf("fingerprint = %q, want the hash of the supplied line text %q", first.LineFingerprint, want)
	}

	// A second store for the same pull request sees the same ledger.
	again := mustPullRequestStore(t, testPullRequest(), configDir)
	listed, err := again.List(nil)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(listed, []Note{first, second}) {
		t.Fatalf("listed = %#v, want both notes in order", listed)
	}

	// Editing a body or state does not touch the anchor, so it needs no lines.
	body := "reworded"
	edited, err := store.Edit(first.ID, EditInput{Body: &body})
	if err != nil {
		t.Fatal(err)
	}
	if edited.Body != body || edited.LineFingerprint != first.LineFingerprint || edited.Line != first.Line {
		t.Fatalf("edited = %#v", edited)
	}
	resolved := StateResolved
	if edited, err = store.Edit(first.ID, EditInput{State: &resolved}); err != nil || edited.State != StateResolved {
		t.Fatalf("resolve = %#v, %v", edited, err)
	}
	open := StateOpen
	if onlyOpen, err := store.List(&open); err != nil || len(onlyOpen) != 1 || onlyOpen[0].ID != second.ID {
		t.Fatalf("open notes = %#v, %v", onlyOpen, err)
	}

	removed, err := store.Remove(second.ID)
	if err != nil || removed.ID != second.ID {
		t.Fatalf("Remove = %#v, %v", removed, err)
	}
	if remaining, err := store.List(nil); err != nil || len(remaining) != 1 || remaining[0].ID != first.ID {
		t.Fatalf("remaining = %#v, %v", remaining, err)
	}
}

func TestPullRequestAddFingerprintsTheSuppliedLineText(t *testing.T) {
	t.Parallel()

	// The same text hashes the same way whether it came from a file or a diff.
	worktree, _ := newTestStore(t) // source.go is "first\nsecond\n"
	fromFile := mustAdd(t, worktree, AddInput{File: "source.go", Line: 2, Body: "file", Author: AuthorUser})

	store, _ := newPullRequestTestStore(t)
	lines := diffLines{
		"a.go":     {"x", "second"},
		"b.go":     {"second\r"}, // a CRLF terminator is not part of the line
		"c.go":     {"Second"},
		"blank.go": {""},
	}
	anchored := store.WithLines(lines.lookup)
	fromDiff := mustAdd(t, anchored, AddInput{File: "a.go", Line: 2, Body: "diff", Author: AuthorUser})
	if fromDiff.LineFingerprint != fromFile.LineFingerprint {
		t.Fatalf("diff fingerprint %q differs from the file fingerprint %q for equal text", fromDiff.LineFingerprint, fromFile.LineFingerprint)
	}
	if crlf := mustAdd(t, anchored, AddInput{File: "b.go", Line: 1, Body: "crlf", Author: AuthorUser}); crlf.LineFingerprint != fromFile.LineFingerprint {
		t.Fatalf("CRLF text fingerprint = %q, want the LF fingerprint %q", crlf.LineFingerprint, fromFile.LineFingerprint)
	}
	if other := mustAdd(t, anchored, AddInput{File: "c.go", Line: 1, Body: "case", Author: AuthorUser}); other.LineFingerprint == fromFile.LineFingerprint {
		t.Fatal("different text produced the same fingerprint")
	}
	if blank := mustAdd(t, anchored, AddInput{File: "blank.go", Line: 1, Body: "blank", Author: AuthorUser}); blank.LineFingerprint != textSum("") {
		t.Fatalf("blank line fingerprint = %q, want %q", blank.LineFingerprint, textSum(""))
	}
}

// Indentation and trailing spaces are part of a line: a note on "  x " is no
// longer about "x " or "  x", and the sync says so.
func TestPullRequestFingerprintPinsLeadingAndTrailingWhitespace(t *testing.T) {
	t.Parallel()

	const written = "  x "
	for name, now := range map[string]string{
		"leading whitespace removed":  "x ",
		"trailing whitespace removed": "  x",
		"both removed":                "x",
		"tab for the indentation":     "\tx ",
		"more trailing whitespace":    "  x  ",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			store, _ := newPullRequestTestStore(t)
			before := diffLines{"main.go": {written}}
			note := mustAdd(t, store.WithLines(before.lookup), AddInput{File: "main.go", Line: 1, Body: "b", Author: AuthorUser})
			if note.LineFingerprint != textSum(written) {
				t.Fatalf("fingerprint = %q, want the hash of %q as written", note.LineFingerprint, written)
			}

			after := diffLines{"main.go": {now}}
			if result, err := store.WithLines(after.lookup).Sync(); err != nil || len(result.Staled) != 1 {
				t.Fatalf("sync with the line now %q = %+v, %v; want the note staled", now, result, err)
			}
		})
	}

	store, _ := newPullRequestTestStore(t)
	same := diffLines{"main.go": {written}}
	mustAdd(t, store.WithLines(same.lookup), AddInput{File: "main.go", Line: 1, Body: "b", Author: AuthorUser})
	if result, err := store.WithLines(same.lookup).Sync(); err != nil || result.Checked != 1 || len(result.Staled) != 0 {
		t.Fatalf("sync with the line unchanged = %+v, %v; want it left open", result, err)
	}
}

// A CRLF terminator is not part of a line, but only one carriage return is the
// terminator's: any other stays, as it does for a line read from disk.
func TestPullRequestFingerprintDropsOnlyOneTrailingCarriageReturn(t *testing.T) {
	t.Parallel()

	worktree, root := newTestStore(t)
	writeTestSource(t, root, "cr.go", "a\rb\r\nx\r\r\n\r\n")
	store, _ := newPullRequestTestStore(t)
	lines := diffLines{"cr.go": {"a\rb\r", "x\r\r", "\r"}}
	anchored := store.WithLines(lines.lookup)

	for _, test := range []struct {
		line   int
		hashed string
	}{
		{1, "a\rb"}, // the CR inside the line stays; the one before the terminator goes
		{2, "x\r"},  // one of two trailing CRs goes
		{3, ""},     // a lone CR is the terminator of an empty line
	} {
		note := mustAdd(t, anchored, AddInput{File: "cr.go", Line: test.line, Body: "b", Author: AuthorUser})
		if want := textSum(test.hashed); note.LineFingerprint != want {
			t.Errorf("line %d fingerprint = %q, want the hash of %q", test.line, note.LineFingerprint, test.hashed)
		}
		if fromFile := mustAdd(t, worktree, AddInput{File: "cr.go", Line: test.line, Body: "b", Author: AuthorUser}); fromFile.LineFingerprint != note.LineFingerprint {
			t.Errorf("line %d fingerprint = %q, but the same line read from disk hashes to %q", test.line, note.LineFingerprint, fromFile.LineFingerprint)
		}
	}
}

func TestPullRequestAddRejectsLinesItCannotAnchor(t *testing.T) {
	t.Parallel()

	store, _ := newPullRequestTestStore(t)
	lookupErr := errors.New("patch unavailable")
	lines := diffLines{"main.go": {"one", "two"}, "multi.go": {"one\ntwo"}}
	failing := func(string, int) (string, bool, error) { return "", false, lookupErr }

	for name, test := range map[string]struct {
		store *Store
		input AddInput
		code  string
	}{
		"line outside the diff": {store.WithLines(lines.lookup), AddInput{File: "main.go", Line: 3, Body: "b", Author: AuthorUser}, "invalid_anchor"},
		"file outside the diff": {store.WithLines(lines.lookup), AddInput{File: "other.go", Line: 1, Body: "b", Author: AuthorUser}, "invalid_anchor"},
		"zero line":             {store.WithLines(lines.lookup), AddInput{File: "main.go", Line: 0, Body: "b", Author: AuthorUser}, "invalid_anchor"},
		"absolute path":         {store.WithLines(lines.lookup), AddInput{File: "/main.go", Line: 1, Body: "b", Author: AuthorUser}, "invalid_anchor"},
		"traversal path":        {store.WithLines(lines.lookup), AddInput{File: "../main.go", Line: 1, Body: "b", Author: AuthorUser}, "invalid_anchor"},
		"multi-line text":       {store.WithLines(lines.lookup), AddInput{File: "multi.go", Line: 1, Body: "b", Author: AuthorUser}, "invalid_anchor"},
		"lookup failure":        {store.WithLines(failing), AddInput{File: "main.go", Line: 1, Body: "b", Author: AuthorUser}, "anchor_source"},
		"no lines supplied":     {store, AddInput{File: "main.go", Line: 1, Body: "b", Author: AuthorUser}, "anchor_source"},
		"empty body":            {store.WithLines(lines.lookup), AddInput{File: "main.go", Line: 1, Body: "", Author: AuthorUser}, "invalid_arguments"},
		"invalid author":        {store.WithLines(lines.lookup), AddInput{File: "main.go", Line: 1, Body: "b", Author: "bot"}, "invalid_author"},
	} {
		if _, err := test.store.Add(test.input); errorCode(err) != test.code {
			t.Errorf("%s: error = %v, want code %s", name, err, test.code)
		}
	}
	if _, err := os.Stat(store.ledgerPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("rejected adds created a ledger: %v", err)
	}
}

func TestPullRequestEditCannotMoveAnAnchorWithoutLines(t *testing.T) {
	t.Parallel()

	store, _ := newPullRequestTestStore(t)
	lines := diffLines{"main.go": {"one", "two"}}
	note := mustAdd(t, store.WithLines(lines.lookup), AddInput{File: "main.go", Line: 1, Body: "b", Author: AuthorUser})
	before, err := os.ReadFile(store.ledgerPath)
	if err != nil {
		t.Fatal(err)
	}

	file, line := "main.go", 2
	if _, err := store.Edit(note.ID, EditInput{File: &file, Line: &line}); errorCode(err) != "anchor_source" {
		t.Fatalf("anchor edit without lines = %v, want anchor_source", err)
	}
	moved, err := store.WithLines(lines.lookup).Edit(note.ID, EditInput{File: &file, Line: &line})
	if err != nil || moved.Line != 2 || moved.LineFingerprint != textSum("two") {
		t.Fatalf("anchor edit with lines = %#v, %v", moved, err)
	}
	after, err := os.ReadFile(store.ledgerPath)
	if err != nil {
		t.Fatal(err)
	}
	if reflect.DeepEqual(before, after) {
		t.Fatal("anchor edit with lines did not persist")
	}
}

func TestPullRequestSyncStalesChangedAndVanishedLines(t *testing.T) {
	t.Parallel()

	store, _ := newPullRequestTestStore(t)
	before := diffLines{
		"changed.go":  {"one", "two"},
		"shifted.go":  {"keep", "move me"},
		"short.go":    {"one", "two"},
		"gone.go":     {"only"},
		"same.go":     {"same"},
		"resolved.go": {"before"},
	}
	anchored := store.WithLines(before.lookup)
	changed := mustAdd(t, anchored, AddInput{File: "changed.go", Line: 2, Body: "changed", Author: AuthorUser})
	shifted := mustAdd(t, anchored, AddInput{File: "shifted.go", Line: 2, Body: "shifted", Author: AuthorUser})
	short := mustAdd(t, anchored, AddInput{File: "short.go", Line: 2, Body: "short", Author: AuthorUser})
	gone := mustAdd(t, anchored, AddInput{File: "gone.go", Line: 1, Body: "gone", Author: AuthorUser})
	same := mustAdd(t, anchored, AddInput{File: "same.go", Line: 1, Body: "same", Author: AuthorUser})
	resolved := mustAdd(t, anchored, AddInput{File: "resolved.go", Line: 1, Body: "resolved", Author: AuthorUser})
	state := StateResolved
	resolved, err := store.Edit(resolved.ID, EditInput{State: &state})
	if err != nil {
		t.Fatal(err)
	}

	after := diffLines{
		"changed.go":  {"one", "TWO"},
		"shifted.go":  {"keep", "inserted above", "move me"}, // same text, new number
		"short.go":    {"one"},
		"same.go":     {"same"},
		"resolved.go": {"after"},
	}
	result, err := store.WithLines(after.lookup).Sync()
	if err != nil {
		t.Fatal(err)
	}
	if result.Checked != 5 || len(result.Staled) != 4 {
		t.Fatalf("sync = %+v, want 5 checked and 4 staled", result)
	}
	byID := notesByID(t, store)
	for _, note := range []Note{changed, shifted, short, gone} {
		got := byID[note.ID]
		if got.State != StateStale || !got.UpdatedAt.After(note.UpdatedAt) {
			t.Errorf("note %q = %#v, want stale and touched", note.Body, got)
		}
	}
	if got := byID[same.ID]; got.State != StateOpen || !got.UpdatedAt.Equal(same.UpdatedAt) {
		t.Errorf("matching note = %#v, want open and untouched", got)
	}
	if got := byID[resolved.ID]; got.State != StateResolved || !got.UpdatedAt.Equal(resolved.UpdatedAt) {
		t.Errorf("resolved note = %#v, want resolved and untouched", got)
	}
}

// A note can only be verified for lines the diff shows. An intact line that
// the diff stops showing (its surrounding change was reverted) reads as gone.
// A pull request has no working tree, so a note can only be verified against
// lines the diff shows. A line that is merely outside the diff's hunks cannot
// be told from a deleted one, and its note goes stale.
func TestPullRequestSyncStalesLinesNoLongerVisibleInTheDiff(t *testing.T) {
	t.Parallel()

	store, _ := newPullRequestTestStore(t)
	visible := diffLines{"main.go": {"context line"}}
	note := mustAdd(t, store.WithLines(visible.lookup), AddInput{File: "main.go", Line: 1, Body: "b", Author: AuthorUser})

	hidden := func(string, int) (string, bool, error) { return "", false, nil }
	if result, err := store.WithLines(hidden).Sync(); err != nil || len(result.Staled) != 1 {
		t.Fatalf("sync = %+v, %v, want the note staled", result, err)
	}
	if got := notesByID(t, store)[note.ID]; got.State != StateStale {
		t.Fatalf("note state = %q, want stale", got.State)
	}
}

func TestPullRequestSyncWithoutStateChangesDoesNotRewriteLedger(t *testing.T) {
	t.Parallel()

	store, _ := newPullRequestTestStore(t)
	lines := diffLines{"main.go": {"one"}}
	mustAdd(t, store.WithLines(lines.lookup), AddInput{File: "main.go", Line: 1, Body: "b", Author: AuthorUser})
	before, err := os.ReadFile(store.ledgerPath)
	if err != nil {
		t.Fatal(err)
	}
	if result, err := store.WithLines(lines.lookup).Sync(); err != nil || result.Checked != 1 || len(result.Staled) != 0 {
		t.Fatalf("sync = %+v, %v", result, err)
	}
	after, err := os.ReadFile(store.ledgerPath)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(before, after) {
		t.Fatal("unchanged sync rewrote the ledger")
	}
}

func TestPullRequestSyncNeverGuessesWhenLinesAreUnavailable(t *testing.T) {
	t.Parallel()

	store, _ := newPullRequestTestStore(t)
	lines := diffLines{"main.go": {"one"}}
	note := mustAdd(t, store.WithLines(lines.lookup), AddInput{File: "main.go", Line: 1, Body: "b", Author: AuthorUser})
	before, err := os.ReadFile(store.ledgerPath)
	if err != nil {
		t.Fatal(err)
	}

	broken := func(string, int) (string, bool, error) { return "", false, errors.New("patch unavailable") }
	for name, synced := range map[string]*Store{
		"lookup fails":      store.WithLines(broken),
		"no lines supplied": store,
	} {
		if _, err := synced.Sync(); errorCode(err) != "anchor_source" {
			t.Errorf("%s: Sync error = %v, want anchor_source", name, err)
		}
		after, err := os.ReadFile(store.ledgerPath)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(before, after) || notesByID(t, store)[note.ID].State != StateOpen {
			t.Errorf("%s: a failed sync changed the ledger", name)
		}
	}
}

// A pull request review syncs when it opens and on every refresh, before any
// note exists. That must not leave the notes directory or a lock file behind in
// the user's config dir.
func TestPullRequestSyncWithoutANoteCreatesNothing(t *testing.T) {
	t.Parallel()

	store, configDir := newPullRequestTestStore(t)
	lines := diffLines{"main.go": {"one"}}
	anchored := store.WithLines(lines.lookup)

	result, err := anchored.Sync()
	if err != nil || result.Checked != 0 || len(result.Staled) != 0 {
		t.Fatalf("sync with no notes = %+v, %v", result, err)
	}
	if entries, err := os.ReadDir(configDir); err != nil || len(entries) != 0 {
		t.Fatalf("a sync with no notes created %v under the config dir (%v)", entries, err)
	}

	// The first note creates what the sync left out, and later syncs verify it.
	note := mustAdd(t, anchored, AddInput{File: "main.go", Line: 1, Body: "first", Author: AuthorUser})
	if result, err := anchored.Sync(); err != nil || result.Checked != 1 || len(result.Staled) != 0 {
		t.Fatalf("sync after the first note = %+v, %v; want it checked and left open", result, err)
	}
	changed := diffLines{"main.go": {"other"}}
	if result, err := store.WithLines(changed.lookup).Sync(); err != nil || len(result.Staled) != 1 {
		t.Fatalf("sync after the line changed = %+v, %v; want the note staled", result, err)
	}
	if got := notesByID(t, store)[note.ID]; got.State != StateStale {
		t.Fatalf("note state = %q, want stale", got.State)
	}
}

// Only pull request stores skip the lock when there is no ledger yet; a
// worktree store keeps preparing its directory and lock file on every sync.
func TestWorktreeSyncWithoutANoteStillPreparesItsDirectoryAndLock(t *testing.T) {
	t.Parallel()

	store, _ := newTestStore(t)
	if _, err := store.Sync(); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(filepath.Dir(store.ledgerPath)); err != nil || !info.IsDir() || info.Mode().Perm() != 0o700 {
		t.Fatalf("notes directory after a worktree sync: %v, %v; want a 0700 directory", info, err)
	}
	if _, err := os.Stat(store.lockPath); err != nil {
		t.Fatalf("a worktree sync did not take the ledger lock: %v", err)
	}
	if _, err := os.Stat(store.ledgerPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a sync with no notes wrote a ledger: %v", err)
	}
}

func TestPullRequestSyncLooksUpEachOpenNoteOnce(t *testing.T) {
	t.Parallel()

	store, _ := newPullRequestTestStore(t)
	lines := diffLines{"main.go": {"a", "b", "c", "d"}}
	anchored := store.WithLines(lines.lookup)
	var ids []string
	for line := 1; line <= 4; line++ {
		ids = append(ids, mustAdd(t, anchored, AddInput{File: "main.go", Line: line, Body: "b", Author: AuthorUser}).ID)
	}
	resolved := StateResolved
	if _, err := store.Edit(ids[0], EditInput{State: &resolved}); err != nil {
		t.Fatal(err)
	}

	var seen []int
	counting := func(file string, line int) (string, bool, error) {
		seen = append(seen, line)
		return lines.lookup(file, line)
	}
	if _, err := store.WithLines(counting).Sync(); err != nil {
		t.Fatal(err)
	}
	slices.Sort(seen)
	if !slices.Equal(seen, []int{2, 3, 4}) {
		t.Fatalf("looked up lines %v, want each open note exactly once", seen)
	}
}

func TestPullRequestAndWorktreeLedgersNeverCrossLoad(t *testing.T) {
	t.Parallel()

	type scope struct {
		name string
		open func(t *testing.T, configDir string) *Store
	}
	lines := diffLines{"main.go": {"one"}}
	openWorktree := func(t *testing.T, configDir string) *Store {
		root := t.TempDir()
		writeTestSource(t, root, "main.go", "one\n")
		store, err := NewStore(root, configDir)
		if err != nil {
			t.Fatal(err)
		}
		return store
	}
	scopes := []scope{
		{"worktree", openWorktree},
		{"other worktree", openWorktree},
		{"pull request 123", func(t *testing.T, configDir string) *Store {
			return mustPullRequestStore(t, testPullRequest(), configDir).WithLines(lines.lookup)
		}},
		{"pull request 124", func(t *testing.T, configDir string) *Store {
			pr := testPullRequest()
			pr.Number = 124
			return mustPullRequestStore(t, pr, configDir).WithLines(lines.lookup)
		}},
	}
	for _, from := range scopes {
		for _, to := range scopes {
			if from.name == to.name {
				continue
			}
			t.Run(from.name+" ledger in "+to.name+" store", func(t *testing.T) {
				t.Parallel()
				configDir := t.TempDir()
				source, target := from.open(t, configDir), to.open(t, configDir)
				mustAdd(t, source, AddInput{File: "main.go", Line: 1, Body: "from", Author: AuthorUser})
				mustAdd(t, target, AddInput{File: "main.go", Line: 1, Body: "to", Author: AuthorUser})

				// Plant the other scope's ledger at this scope's path.
				foreign, err := os.ReadFile(source.ledgerPath)
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(target.ledgerPath, foreign, 0o600); err != nil {
					t.Fatal(err)
				}

				if _, err := target.List(nil); errorCode(err) != "corrupt_ledger" {
					t.Fatalf("List error = %v, want corrupt_ledger", err)
				}
				if _, err := target.Add(AddInput{File: "main.go", Line: 1, Body: "blocked", Author: AuthorUser}); errorCode(err) != "corrupt_ledger" {
					t.Fatalf("Add error = %v, want corrupt_ledger", err)
				}
				after, err := os.ReadFile(target.ledgerPath)
				if err != nil {
					t.Fatal(err)
				}
				if !reflect.DeepEqual(after, foreign) {
					t.Fatal("a rejected foreign ledger was rewritten")
				}
			})
		}
	}
}

func TestLedgerRecordsItsScopeWithoutChangingTheWorktreeFormat(t *testing.T) {
	t.Parallel()

	worktree, _ := newTestStore(t)
	mustAdd(t, worktree, AddInput{File: "source.go", Line: 1, Body: "w", Author: AuthorUser})
	if keys := ledgerKeys(t, worktree.ledgerPath); !slices.Equal(keys, []string{"notes", "version", "worktree"}) {
		t.Fatalf("worktree ledger keys = %v, want the original format", keys)
	}

	store, _ := newPullRequestTestStore(t)
	lines := diffLines{"main.go": {"one"}}
	mustAdd(t, store.WithLines(lines.lookup), AddInput{File: "main.go", Line: 1, Body: "p", Author: AuthorUser})
	if keys := ledgerKeys(t, store.ledgerPath); !slices.Equal(keys, []string{"notes", "pullRequest", "version"}) {
		t.Fatalf("pull request ledger keys = %v", keys)
	}
	var document struct {
		PullRequest string `json:"pullRequest"`
	}
	data, err := os.ReadFile(store.ledgerPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, &document); err != nil || document.PullRequest != "github.com/owner/example-app/pull/123" {
		t.Fatalf("recorded identity = %q, %v", document.PullRequest, err)
	}
}

func TestStoreSameScope(t *testing.T) {
	t.Parallel()

	configDir := t.TempDir()
	root := t.TempDir()
	worktree, err := NewStore(root, configDir)
	if err != nil {
		t.Fatal(err)
	}
	sameWorktree, err := NewStore(root, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	otherWorktree, err := NewStore(t.TempDir(), configDir)
	if err != nil {
		t.Fatal(err)
	}
	pr := mustPullRequestStore(t, testPullRequest(), configDir)
	samePR := mustPullRequestStore(t, PullRequest{Host: "GITHUB.COM", Owner: "owner", Repo: "example-app", Number: 123}, t.TempDir())
	other := testPullRequest()
	other.Number = 7
	otherPR := mustPullRequestStore(t, other, configDir)

	for name, test := range map[string]struct {
		a, b *Store
		want bool
	}{
		"same worktree":                 {worktree, sameWorktree, true},
		"same pull request":             {pr, samePR, true},
		"bound view of the same":        {pr, pr.WithLines(diffLines{}.lookup), true},
		"different worktree":            {worktree, otherWorktree, false},
		"different pull request":        {pr, otherPR, false},
		"worktree against pull request": {worktree, pr, false},
		"pull request against worktree": {pr, worktree, false},
	} {
		if got := test.a.SameScope(test.b); got != test.want {
			t.Errorf("%s: SameScope = %v, want %v", name, got, test.want)
		}
	}
}

func ledgerKeys(t *testing.T, path string) []string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var document map[string]json.RawMessage
	if err := json.Unmarshal(data, &document); err != nil {
		t.Fatal(err)
	}
	keys := make([]string, 0, len(document))
	for key := range document {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	return keys
}
