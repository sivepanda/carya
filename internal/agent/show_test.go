package agent

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// An agent reads a peer's unfinished files straight from their published
// state, before the peer commits anything.
func TestShowReadsAPeersUnfinishedFiles(t *testing.T) {
	isolate(t)
	repo := newRepo(t)
	if err := os.WriteFile(filepath.Join(repo, "old.txt"), []byte("old\n"), 0644); err != nil {
		t.Fatal(err)
	}
	gitRun(t, repo, "add", "old.txt")
	gitRun(t, repo, "-c", "user.name=T", "-c", "user.email=t@e", "commit", "-q", "-m", "old")
	other := filepath.Join(t.TempDir(), "other")
	gitRun(t, repo, "worktree", "add", "-q", other)

	a, err := Bootstrap(repo, "claude")
	if err != nil {
		t.Fatal(err)
	}
	b, err := Bootstrap(other, "claude")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(other, "api"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(other, "api", "iface.go"), []byte("type Engine interface{}\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(other, "shared.txt"), []byte("from b\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(other, "old.txt")); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Snapshot(); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Snapshot(); err != nil {
		t.Fatal(err)
	}

	// A unique prefix is enough; "claude-" alone matches both agents.
	peer, err := a.ResolvePeer(b.UserID[:len("claude-")+3])
	if err != nil {
		t.Fatal(err)
	}
	if peer.UserID != b.UserID {
		t.Fatalf("resolved %s, want %s", peer.UserID, b.UserID)
	}
	if _, err := a.ResolvePeer("claude-"); err == nil || !strings.Contains(err.Error(), "several") {
		t.Fatalf("an ambiguous prefix should say so, got %v", err)
	}
	if _, err := a.ResolvePeer("nobody"); err == nil || !strings.Contains(err.Error(), b.UserID) {
		t.Fatalf("an unknown id should list the known ones, got %v", err)
	}

	f, err := a.PeerFile(peer, []string{"no/such/rel.go", "api/iface.go"})
	if err != nil {
		t.Fatal(err)
	}
	if !f.Exists || f.Path != "api/iface.go" || string(f.Content) != "type Engine interface{}\n" {
		t.Fatalf("unexpected peer file %+v", f)
	}
	if f, err := a.PeerFile(peer, []string{"old.txt"}); err != nil || f.Exists {
		t.Fatalf("old.txt is deleted in their state: %+v %v", f, err)
	}
	if _, err := a.PeerFile(peer, []string{"missing.go"}); err == nil {
		t.Fatal("a file in neither their state nor its base is an error")
	}

	base, err := a.DiffBase(peer)
	if err != nil {
		t.Fatal(err)
	}
	diff, err := a.PeerDiff(peer, "shared.txt", base)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(diff, "-shared") || !strings.Contains(diff, "+from b") {
		t.Fatalf("diff against %s should show their edit:\n%s", base, diff)
	}
}
