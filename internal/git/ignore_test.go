package git

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// ignoreFixture is a checkout whose ignore rules come from every source git
// reads, with a linked worktree nested inside it the way `claude --worktree`
// makes one, and untracked files in each place.
func ignoreFixture(t *testing.T) string {
	t.Helper()
	repo := createMainRepo(t)
	write := func(path, content string) {
		t.Helper()
		full := filepath.Join(repo, path)
		if err := os.MkdirAll(filepath.Dir(full), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
	}
	runGit(t, repo, "worktree", "add", "-q", filepath.Join(repo, ".claude", "worktrees", "agent"))
	write(".claude/worktrees/agent/agent-new.txt", "the agent's own work\n")
	write(".git/info/exclude", ".claude/worktrees/\nexcluded/\n")
	global := filepath.Join(t.TempDir(), "ignore")
	if err := os.WriteFile(global, []byte("*.globalignored\n"), 0644); err != nil {
		t.Fatal(err)
	}
	runGit(t, repo, "config", "core.excludesFile", global)
	write("excluded/x.txt", "x\n")
	write("notes.globalignored", "x\n")
	write("sub/.gitignore", "gen/\n*.log\n!keep.log\n")
	write("sub/gen/out.txt", "x\n")
	write("sub/debug.log", "x\n")
	write("new.txt", "mine\n")
	// A nested clone nothing ignores.
	runGit(t, repo, "init", "-q", filepath.Join(repo, "vendored"))
	write("vendored/lib.txt", "theirs\n")
	return repo
}

func TestWorkingStateTreeLeavesOutIgnoredAndNestedTrees(t *testing.T) {
	repo := ignoreFixture(t)
	tree, err := WorkingStateTree(repo)
	if err != nil {
		t.Fatal(err)
	}
	got := lsTree(t, repo, tree)
	for _, want := range []string{"new.txt", "sub/.gitignore", "tracked.txt"} {
		if _, ok := got[want]; !ok {
			t.Errorf("state is missing %s", want)
		}
	}
	for path := range got {
		for _, bad := range []string{".claude/", "excluded/", "vendored", "sub/gen/", "sub/debug.log", ".globalignored"} {
			if strings.Contains(path, bad) {
				t.Errorf("state should not contain %s", path)
			}
		}
	}
}

func TestWorkingTreeChangesLeavesOutIgnoredAndNestedTrees(t *testing.T) {
	repo := ignoreFixture(t)
	// Remove the info/exclude entry for worktrees: they must be skipped
	// even when nothing ignores them.
	if err := os.WriteFile(filepath.Join(repo, ".git", "info", "exclude"), []byte("excluded/\n"), 0644); err != nil {
		t.Fatal(err)
	}
	paths, err := WorkingTreeChanges(repo)
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(paths, "\n")
	if !strings.Contains(joined, "new.txt") {
		t.Errorf("missing new.txt: %v", paths)
	}
	for _, bad := range []string{".claude", "excluded", "vendored", "sub/gen", "debug.log", "globalignored"} {
		if strings.Contains(joined, bad) {
			t.Errorf("changes should not include %s: %v", bad, paths)
		}
	}
}

func TestIgnoreMatcherUsesEveryGitIgnoreSource(t *testing.T) {
	repo := ignoreFixture(t)
	m := NewIgnoreMatcher(repo)
	defer m.Close()
	cases := []struct {
		path  string
		dir   bool
		want  bool
		cause string
	}{
		{".claude/worktrees", true, true, "info/exclude"},
		{"excluded", true, true, "info/exclude"},
		{"excluded/x.txt", false, true, "info/exclude"},
		{"notes.globalignored", false, true, "core.excludesFile"},
		{"sub/gen", true, true, "nested .gitignore"},
		{"sub/debug.log", false, true, "nested .gitignore"},
		{"sub/keep.log", false, false, "negated pattern"},
		{"new.txt", false, false, "untracked, not ignored"},
		{"tracked.txt", false, false, "tracked"},
		{"sub", true, false, "plain directory"},
	}
	// Ask twice: the second round comes from the cache.
	for round := 0; round < 2; round++ {
		for _, c := range cases {
			if got := m.Ignored(c.path, c.dir); got != c.want {
				t.Errorf("Ignored(%s) = %v, want %v (%s)", c.path, got, c.want, c.cause)
			}
		}
	}

	// A tracked file inside an ignored directory stays visible, and so does
	// the directory.
	runGit(t, repo, "add", "-f", "excluded/x.txt")
	m.Reset()
	if m.Ignored("excluded/x.txt", false) || m.Ignored("excluded", true) {
		t.Error("a tracked file and the directory holding it must not count as ignored")
	}

	if !IsNestedRepo(filepath.Join(repo, ".claude", "worktrees", "agent")) || !IsNestedRepo(filepath.Join(repo, "vendored")) {
		t.Error("linked worktrees and nested clones are nested repositories")
	}
	if IsNestedRepo(filepath.Join(repo, "sub")) {
		t.Error("a plain directory is not a nested repository")
	}
}

// `carya setup` appends to info/exclude while a daemon may already be
// running; the matcher must pick the new entry up without a restart.
func TestIgnoreMatcherNoticesInfoExcludeChanges(t *testing.T) {
	repo := ignoreFixture(t)
	m := NewIgnoreMatcher(repo)
	defer m.Close()
	if m.Ignored("new.txt", false) {
		t.Fatal("new.txt starts out not ignored")
	}
	exclude := filepath.Join(repo, ".git", "info", "exclude")
	f, err := os.OpenFile(exclude, os.O_APPEND|os.O_WRONLY, 0644)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString("new.txt\n"); err != nil {
		t.Fatal(err)
	}
	f.Close()
	m.mu.Lock()
	m.checkedAt = m.checkedAt.Add(-2 * excludeRecheck)
	m.mu.Unlock()
	if !m.Ignored("new.txt", false) {
		t.Fatal("an entry added to info/exclude should take effect")
	}
}

func TestIgnoreMatcherOutsideARepository(t *testing.T) {
	m := NewIgnoreMatcher(t.TempDir())
	defer m.Close()
	if m.Ignored("anything.txt", false) {
		t.Error("with no repository nothing is ignored")
	}
}

func TestIsEditorTempFile(t *testing.T) {
	for name, want := range map[string]bool{
		"src/host/HostView.cpp.tmp.1015418.9759a049fee9": true,
		"ZenCefRuntime.cpp.tmp.128366.ab12":              true,
		"notes.tmp":                                      true,
		"main.go~":                                       true,
		".main.go.swp":                                   true,
		".#main.go":                                      true,
		"page.tmpl":                                      false, // the old watcher skipped any name containing ".tmp"
		"report.tmp.md":                                  false,
		"main.go":                                        false,
	} {
		if got := IsEditorTempFile(name); got != want {
			t.Errorf("IsEditorTempFile(%q) = %v, want %v", name, got, want)
		}
	}
}
