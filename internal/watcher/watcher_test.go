package watcher

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func TestCaryaDirectoryIsAlwaysIgnored(t *testing.T) {
	root := t.TempDir()
	w := &Watcher{watchDir: root}

	if !w.shouldIgnore(filepath.Join(root, ".carya"), true) {
		t.Fatal("expected .carya directory to be ignored")
	}
	if !w.shouldIgnore(filepath.Join(root, ".carya", "chunks.db"), false) {
		t.Fatal("expected files within .carya to be ignored")
	}
}

func gitIn(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}
}

// The daemon in a main checkout used to watch and publish every file of the
// agent worktrees under .claude/worktrees, and anything else ignored only
// through info/exclude, core.excludesFile or a nested .gitignore, because the
// watcher read nothing but the root .gitignore.
func TestWatcherFollowsGitIgnoreRulesAndSkipsNestedWorktrees(t *testing.T) {
	root := t.TempDir()
	gitIn(t, root, "init", "-q", "-b", "main")
	writeFile(t, filepath.Join(root, "src", "app.go"), "package app\n")
	writeFile(t, filepath.Join(root, "vendor", "kept.txt"), "tracked under an ignored dir\n")
	writeFile(t, filepath.Join(root, "sub", ".gitignore"), "gen/\n")
	gitIn(t, root, "add", ".")
	gitIn(t, root, "-c", "user.name=T", "-c", "user.email=t@e", "commit", "-q", "-m", "init")

	// A linked worktree inside the checkout, not ignored by anything, the
	// way `claude --worktree` makes them.
	gitIn(t, root, "worktree", "add", "-q", "-b", "agent", filepath.Join(root, "trees", "agent"))
	writeFile(t, filepath.Join(root, ".git", "info", "exclude"), "excluded/\nvendor/\n")
	globalExcludes := filepath.Join(t.TempDir(), "ignore")
	writeFile(t, globalExcludes, "*.globalignored\n")
	gitIn(t, root, "config", "core.excludesFile", globalExcludes)
	writeFile(t, filepath.Join(root, "excluded", "deep", "x.txt"), "x\n")
	writeFile(t, filepath.Join(root, "sub", "gen", "out.txt"), "x\n")

	h := newRecordingHandler()
	w, err := New(h)
	if err != nil {
		t.Fatal(err)
	}
	if err := w.Start(root); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(w.Stop)

	for _, dir := range []string{"trees/agent", "trees/agent/src", "excluded", "excluded/deep", "sub/gen", ".git"} {
		if w.dirs[filepath.Join(root, dir)] {
			t.Errorf("%s should not be watched", dir)
		}
	}
	for _, dir := range []string{"src", "sub", "vendor"} {
		if !w.dirs[filepath.Join(root, dir)] {
			t.Errorf("%s should be watched", dir)
		}
	}
	for rel, want := range map[string]bool{
		"src/app.go":             true,
		"src/new.go":             true,
		"vendor/kept.txt":        true, // tracked, so git does not ignore it
		"vendor/other.txt":       false,
		"trees/agent/src/app.go": false,
		"excluded/deep/x.txt":    false,
		"sub/gen/out.txt":        false,
		"src/a.globalignored":    false,
		".carya/chunks.db":       false,
	} {
		if got := w.ShouldTrackRel(rel); got != want {
			t.Errorf("ShouldTrackRel(%s) = %v, want %v", rel, got, want)
		}
	}

	// Edits inside the nested worktree are never reported, even once its
	// files change; edits in the checkout are.
	writeFile(t, filepath.Join(root, "trees", "agent", "src", "app.go"), "package changed\n")
	writeFile(t, filepath.Join(root, "src", "a.globalignored"), "x\n")
	writeFile(t, filepath.Join(root, "vendor", "kept.txt"), "edited\n")
	writeFile(t, filepath.Join(root, "src", "app.go"), "package edited\n")
	waitFor(t, "edit to src/app.go", func() bool {
		c, _ := h.state(filepath.Join("src", "app.go"))
		return string(c) == "package edited\n"
	})
	waitFor(t, "edit to tracked vendor/kept.txt", func() bool {
		c, _ := h.state(filepath.Join("vendor", "kept.txt"))
		return string(c) == "edited\n"
	})

	// A worktree created while the daemon runs is skipped too.
	gitIn(t, root, "worktree", "add", "-q", "-b", "late", filepath.Join(root, "trees", "late"))
	time.Sleep(200 * time.Millisecond)
	writeFile(t, filepath.Join(root, "trees", "late", "src", "app.go"), "package late\n")
	time.Sleep(200 * time.Millisecond)

	h.mu.Lock()
	defer h.mu.Unlock()
	for p := range h.seen {
		if filepath.Dir(p) == "trees" || len(p) > 5 && p[:6] == "trees"+string(filepath.Separator) || filepath.Ext(p) == ".globalignored" {
			t.Errorf("reported %s, which git ignores or another worktree owns", p)
		}
	}
}
