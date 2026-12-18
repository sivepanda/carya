package init

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// `carya init` used to append .carya/ to the tracked .gitignore.
func TestInitializeChangesNoTrackedFiles(t *testing.T) {
	root := t.TempDir()
	run := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = root
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return string(out)
	}
	run("init", "-q", "-b", "main")
	if err := os.WriteFile(filepath.Join(root, ".gitignore"), []byte("dist/\n"), 0644); err != nil {
		t.Fatal(err)
	}
	run("add", ".gitignore")
	run("-c", "user.name=T", "-c", "user.email=t@e", "commit", "-q", "-m", "init")
	t.Chdir(root)

	i, err := NewInitializer([]string{"teamsync"})
	if err != nil {
		t.Fatal(err)
	}
	if err := i.Initialize(); err != nil {
		t.Fatal(err)
	}
	if status := run("status", "--porcelain", "--untracked-files=all"); status != "" {
		t.Fatalf("init changed the checkout:\n%s", status)
	}
	if _, err := os.Stat(filepath.Join(root, "carya.json")); err == nil {
		t.Fatal("init without housekeeping must not create carya.json")
	}
}
