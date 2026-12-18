package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"carya/internal/harness"
	"carya/internal/repository"
)

func setupFor(t *testing.T, name string) harnessSetup {
	t.Helper()
	for _, h := range harnessSetups {
		if h.name == name {
			return h
		}
	}
	t.Fatalf("no harness %q", name)
	return harnessSetup{}
}

func TestSetupTargetFromALinkedWorktree(t *testing.T) {
	run := func(dir string, args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	main := t.TempDir()
	run(main, "init", "-q", "-b", "trunk")
	if err := os.WriteFile(filepath.Join(main, "f.txt"), []byte("x\n"), 0644); err != nil {
		t.Fatal(err)
	}
	run(main, "add", "f.txt")
	run(main, "-c", "user.name=T", "-c", "user.email=t@e", "commit", "-q", "-m", "init")
	wt := filepath.Join(t.TempDir(), "wt")
	run(main, "worktree", "add", "-q", "-b", "feature", wt)

	resolve := func(p string) string {
		r, err := filepath.EvalSymlinks(filepath.Dir(filepath.Dir(p)))
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	mainResolved, _ := filepath.EvalSymlinks(main)
	wtResolved, _ := filepath.EvalSymlinks(wt)

	wtRepo, err := repository.NewAt(wt)
	if err != nil {
		t.Fatal(err)
	}

	// Codex reads project hooks only from the main checkout.
	path, notes, err := setupTarget(setupFor(t, "codex"), harness.ScopeLocal, wtRepo)
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Base(path) != "hooks.json" || resolve(path) != mainResolved {
		t.Fatalf("codex hooks from a worktree should go in the main checkout, got %s", path)
	}
	if len(notes) != 1 || !strings.Contains(notes[0], "linked worktree") {
		t.Fatalf("setup should say why it wrote the main checkout's file: %q", notes)
	}

	_, notes, err = setupTarget(setupFor(t, "codex"), harness.ScopeProject, wtRepo)
	if err != nil {
		t.Fatal(err)
	}
	if len(notes) != 2 || !strings.Contains(notes[1], "(trunk)") {
		t.Fatalf("project scope should name the main checkout's branch: %q", notes)
	}

	// Claude Code reads settings from the worktree itself.
	path, notes, err = setupTarget(setupFor(t, "claude"), harness.ScopeLocal, wtRepo)
	if err != nil {
		t.Fatal(err)
	}
	if resolve(path) != wtResolved || len(notes) != 0 {
		t.Fatalf("claude settings belong in the worktree, got %s %q", path, notes)
	}

	// In the main checkout nothing changes.
	mainRepo, err := repository.NewAt(main)
	if err != nil {
		t.Fatal(err)
	}
	path, notes, err = setupTarget(setupFor(t, "codex"), harness.ScopeLocal, mainRepo)
	if err != nil {
		t.Fatal(err)
	}
	if resolve(path) != mainResolved || len(notes) != 0 {
		t.Fatalf("main checkout: got %s %q", path, notes)
	}
}

// The README promises "Setup changes no tracked files": local-scope setup
// must leave `git status` clean in a main checkout and in a linked worktree
// (whose info/exclude is the main checkout's), and must not create the
// housekeeping config carya.json.
func TestLocalSetupChangesNoTrackedFiles(t *testing.T) {
	run := func(dir string, args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return string(out)
	}
	main := t.TempDir()
	run(main, "init", "-q", "-b", "trunk")
	if err := os.WriteFile(filepath.Join(main, ".gitignore"), []byte("dist/\n"), 0644); err != nil {
		t.Fatal(err)
	}
	run(main, "add", ".gitignore")
	run(main, "-c", "user.name=T", "-c", "user.email=t@e", "commit", "-q", "-m", "init")
	wt := filepath.Join(t.TempDir(), "wt")
	run(main, "worktree", "add", "-q", "-b", "feature", wt)

	for _, dir := range []string{main, wt} {
		for _, name := range []string{"claude", "codex", "opencode"} {
			h := setupFor(t, name)
			repo, err := repository.NewAt(dir)
			if err != nil {
				t.Fatal(err)
			}
			path, _, err := setupTarget(h, harness.ScopeLocal, repo)
			if err != nil {
				t.Fatal(err)
			}
			if _, _, _, _, err := installSetup(h, dir, path, harness.ScopeLocal, ""); err != nil {
				t.Fatalf("setup %s in %s: %v", name, dir, err)
			}
		}
		if status := run(dir, "status", "--porcelain", "--untracked-files=all", "--ignored=no"); status != "" {
			t.Fatalf("setup changed the checkout %s:\n%s", dir, status)
		}
		if _, err := os.Stat(filepath.Join(dir, "carya.json")); err == nil {
			t.Fatalf("setup created carya.json in %s", dir)
		}
	}
	if gi, _ := os.ReadFile(filepath.Join(main, ".gitignore")); string(gi) != "dist/\n" {
		t.Fatalf(".gitignore changed: %q", gi)
	}
}
