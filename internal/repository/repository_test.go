package repository

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestNewFindsGitRootFromSubdirectory(t *testing.T) {
	root := t.TempDir()
	cmd := exec.Command("git", "init")
	cmd.Dir = root
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git init: %v\n%s", err, output)
	}
	subdir := filepath.Join(root, "nested", "directory")
	if err := os.MkdirAll(subdir, 0755); err != nil {
		t.Fatalf("create subdirectory: %v", err)
	}
	oldWD, err := os.Getwd()
	if err != nil {
		t.Fatalf("get working directory: %v", err)
	}
	defer os.Chdir(oldWD)
	if err := os.Chdir(subdir); err != nil {
		t.Fatalf("change directory: %v", err)
	}

	repo, err := New()
	if err != nil {
		t.Fatalf("create repository: %v", err)
	}
	if repo.RootPath() != root {
		t.Fatalf("expected root %q, got %q", root, repo.RootPath())
	}
}

func TestRepositoryPathsAndEnsureExists(t *testing.T) {
	root := t.TempDir()
	r := &Repository{rootPath: root, caryaPath: filepath.Join(root, ".carya")}

	if r.Exists() {
		t.Fatal("repository should not exist before EnsureExists")
	}
	if err := r.EnsureExists(); err != nil {
		t.Fatalf("ensure exists: %v", err)
	}
	if !r.Exists() {
		t.Fatal("repository should exist after EnsureExists")
	}

	if got := r.DBPath(); got != filepath.Join(root, ".carya", "chunks.db") {
		t.Fatalf("unexpected DBPath: %s", got)
	}
	if got := r.ShadowPath(); got != filepath.Join(root, ".carya", "shadow") {
		t.Fatalf("unexpected ShadowPath: %s", got)
	}
}

func gitT(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return string(out)
}

// .carya/ is kept out of git through the common git dir's info/exclude, so
// the tracked .gitignore never changes, including from a linked worktree.
func TestEnsureLocallyIgnoredChangesNoTrackedFile(t *testing.T) {
	main := t.TempDir()
	gitT(t, main, "init", "-q", "-b", "main")
	if err := os.WriteFile(filepath.Join(main, ".gitignore"), []byte("dist/\n"), 0644); err != nil {
		t.Fatal(err)
	}
	gitT(t, main, "add", ".gitignore")
	gitT(t, main, "-c", "user.name=T", "-c", "user.email=t@e", "commit", "-q", "-m", "init")
	wt := filepath.Join(t.TempDir(), "wt")
	gitT(t, main, "worktree", "add", "-q", "-b", "wt", wt)

	for _, root := range []string{wt, main} {
		r, err := NewAt(root)
		if err != nil {
			t.Fatal(err)
		}
		if err := r.EnsureExists(); err != nil {
			t.Fatal(err)
		}
		for i := 0; i < 2; i++ {
			if err := r.EnsureLocallyIgnored(); err != nil {
				t.Fatal(err)
			}
		}
		if status := gitT(t, root, "status", "--porcelain", "--untracked-files=all"); status != "" {
			t.Fatalf("status in %s should be clean, got:\n%s", root, status)
		}
	}

	exclude, err := os.ReadFile(filepath.Join(main, ".git", "info", "exclude"))
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(string(exclude), ".carya/"); n != 1 {
		t.Fatalf("info/exclude should list .carya/ once, got %d:\n%s", n, exclude)
	}
	if gi, _ := os.ReadFile(filepath.Join(main, ".gitignore")); string(gi) != "dist/\n" {
		t.Fatalf(".gitignore changed: %q", gi)
	}
}
