package git

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

// excludeRecheck is how often Ignored looks at info/exclude and
// core.excludesFile for changes, which no watched directory reports.
const excludeRecheck = time.Second

// IgnoreMatcher answers "does git ignore this path?" with git's own rules:
// every .gitignore, .git/info/exclude (the common dir's, for a linked
// worktree) and core.excludesFile. It keeps one `git check-ignore --stdin`
// process open, so each question is a pipe round trip rather than a process
// spawn, and caches the answers.
//
// Like git, it never calls a tracked file ignored, and it reports an ignored
// directory as ignored only when nothing under it is tracked, so callers that
// skip ignored directories still see edits to tracked files inside them.
//
// It is safe for concurrent use. When git cannot answer (no git, or root is
// not a repository) every path is reported as not ignored.
type IgnoreMatcher struct {
	root string

	mu     sync.Mutex
	cache  map[string]bool
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	stdout *bufio.Reader
	broken bool

	excludeFiles []string  // info/exclude and core.excludesFile, once known
	excludeStamp string    // their sizes and mtimes when last checked
	checkedAt    time.Time // when excludeStamp was taken
}

// NewIgnoreMatcher returns a matcher for the working tree at root. The git
// process starts on the first question.
func NewIgnoreMatcher(root string) *IgnoreMatcher {
	return &IgnoreMatcher{root: root, cache: make(map[string]bool)}
}

// Ignored reports whether git ignores rel, a slash- or OS-separated path
// relative to the root. isDir must say whether rel is a directory.
func (m *IgnoreMatcher) Ignored(rel string, isDir bool) bool {
	rel = filepath.ToSlash(filepath.Clean(rel))
	if rel == "." || rel == "" {
		return false
	}
	key := rel
	if isDir {
		key += "/"
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	m.recheckExcludesLocked()
	if v, ok := m.cache[key]; ok {
		return v
	}
	ignored, ok := m.query(rel)
	if !ok {
		return false
	}
	if ignored && isDir && m.hasTracked(rel) {
		ignored = false
	}
	m.cache[key] = ignored
	return ignored
}

// Reset forgets cached answers and restarts git, which caches ignore files
// itself. Call it when an ignore file changes.
func (m *IgnoreMatcher) Reset() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.stopLocked()
	m.cache = make(map[string]bool)
	m.broken = false
}

// recheckExcludesLocked resets the matcher when info/exclude or
// core.excludesFile changed since it last looked (`carya setup` appends to
// info/exclude while a daemon may be running), at most once a second.
func (m *IgnoreMatcher) recheckExcludesLocked() {
	now := time.Now()
	if !m.checkedAt.IsZero() && now.Sub(m.checkedAt) < excludeRecheck {
		return
	}
	m.checkedAt = now
	if m.excludeFiles == nil {
		m.excludeFiles = m.findExcludeFiles()
	}
	var b strings.Builder
	for _, f := range m.excludeFiles {
		if info, err := os.Stat(f); err == nil {
			fmt.Fprintf(&b, "%s %d %d;", f, info.Size(), info.ModTime().UnixNano())
		} else {
			fmt.Fprintf(&b, "%s missing;", f)
		}
	}
	stamp := b.String()
	if m.excludeStamp != "" && stamp != m.excludeStamp {
		m.stopLocked()
		m.cache = make(map[string]bool)
		m.broken = false
	}
	m.excludeStamp = stamp
}

// findExcludeFiles locates the repository's info/exclude (the common dir's,
// for a linked worktree) and the user's core.excludesFile, defaulting to
// $XDG_CONFIG_HOME/git/ignore as git does.
func (m *IgnoreMatcher) findExcludeFiles() []string {
	files := []string{}
	if out, err := m.gitOutput("rev-parse", "--git-path", "info/exclude"); err == nil && out != "" {
		if !filepath.IsAbs(out) {
			out = filepath.Join(m.root, out)
		}
		files = append(files, out)
	}
	if out, err := m.gitOutput("config", "--path", "--get", "core.excludesFile"); err == nil && out != "" {
		files = append(files, out)
	} else if xdg := os.Getenv("XDG_CONFIG_HOME"); xdg != "" {
		files = append(files, filepath.Join(xdg, "git", "ignore"))
	} else if home, err := os.UserHomeDir(); err == nil {
		files = append(files, filepath.Join(home, ".config", "git", "ignore"))
	}
	return files
}

func (m *IgnoreMatcher) gitOutput(args ...string) (string, error) {
	cmd := exec.Command("git", args...)
	cmd.Dir = m.root
	out, err := cmd.Output()
	return strings.TrimSpace(string(out)), err
}

// Close stops the git process.
func (m *IgnoreMatcher) Close() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.stopLocked()
}

func (m *IgnoreMatcher) stopLocked() {
	if m.cmd == nil {
		return
	}
	_ = m.stdin.Close()
	_ = m.cmd.Wait()
	m.cmd, m.stdin, m.stdout = nil, nil, nil
}

func (m *IgnoreMatcher) startLocked() error {
	cmd := exec.Command("git", "check-ignore", "--stdin", "-z", "--verbose", "--non-matching")
	cmd.Dir = m.root
	// Without GIT_FLUSH git buffers its answers while stdin is a pipe.
	cmd.Env = append(os.Environ(), "GIT_FLUSH=1")
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	m.cmd, m.stdin, m.stdout = cmd, stdin, bufio.NewReader(stdout)
	return nil
}

// query asks git about one path. ok is false when git could not answer.
func (m *IgnoreMatcher) query(rel string) (ignored, ok bool) {
	if m.broken || strings.ContainsRune(rel, 0) {
		return false, false
	}
	for attempt := 0; attempt < 2; attempt++ {
		if m.cmd == nil {
			if err := m.startLocked(); err != nil {
				m.broken = true
				return false, false
			}
		}
		ignored, err := m.ask(rel)
		if err == nil {
			return ignored, true
		}
		// git exits on a path it rejects (beyond a symlink, say) and when
		// root is not a repository; restart once, then give up on the path.
		m.stopLocked()
	}
	if !m.isRepo() {
		m.broken = true
	}
	return false, false
}

func (m *IgnoreMatcher) ask(rel string) (bool, error) {
	if _, err := io.WriteString(m.stdin, rel+"\x00"); err != nil {
		return false, err
	}
	// --verbose --non-matching prints source, line, pattern and path for
	// every path; the source is empty when nothing matched.
	var fields [4]string
	for i := range fields {
		f, err := m.stdout.ReadString(0)
		if err != nil {
			return false, fmt.Errorf("read check-ignore: %w", err)
		}
		fields[i] = strings.TrimSuffix(f, "\x00")
	}
	pattern := fields[2]
	// A matching negated pattern ("!keep.log") un-ignores the path.
	return fields[0] != "" && !strings.HasPrefix(pattern, "!"), nil
}

func (m *IgnoreMatcher) hasTracked(dir string) bool {
	cmd := exec.Command("git", "ls-files", "--cached", "-z", "--", dir+"/")
	cmd.Dir = m.root
	out, err := cmd.Output()
	return err == nil && len(out) > 0
}

func (m *IgnoreMatcher) isRepo() bool {
	cmd := exec.Command("git", "rev-parse", "--is-inside-work-tree")
	cmd.Dir = m.root
	return cmd.Run() == nil
}

// IsNestedRepo reports whether dir is the top of another git working tree,
// such as a nested clone or a linked worktree (`claude --worktree` puts them
// under .claude/worktrees). Such trees belong to their own checkout, so Carya
// never watches or publishes them.
func IsNestedRepo(dir string) bool {
	_, err := os.Lstat(filepath.Join(dir, ".git"))
	return err == nil
}

// atomicSaveTemp matches the temp file editors and tools write before
// renaming it over the original: <name>.tmp.<pid>.<hex>, as Claude Code and
// others do.
var atomicSaveTemp = regexp.MustCompile(`\.tmp\.[0-9]+\.[0-9a-fA-F]+$`)

// IsEditorTempFile reports whether the file name (a path's base) is an
// editor's short-lived scratch file: an atomic-save temp, a .tmp file, a
// backup ending in ~, a vim swap file or an Emacs lock file. Carya does not
// publish or chunk such files unless git already tracks them.
func IsEditorTempFile(name string) bool {
	name = filepath.Base(name)
	switch {
	case atomicSaveTemp.MatchString(name),
		strings.HasSuffix(name, ".tmp"),
		strings.HasSuffix(name, "~"),
		strings.HasSuffix(name, ".swp"),
		strings.HasSuffix(name, ".swo"),
		strings.HasSuffix(name, ".swx"),
		strings.HasPrefix(name, ".#"):
		return true
	}
	return false
}
