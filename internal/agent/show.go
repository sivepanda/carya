package agent

import (
	"fmt"
	"os/exec"
	"sort"
	"strings"

	"carya/internal/git"
)

// PeerFile is one file as a peer's published state has it.
type PeerFile struct {
	State   git.UserRef
	Path    string // checkout-relative, slash-separated
	Exists  bool   // false when their state deletes the file
	Content []byte
}

// ResolvePeer finds a published state by user or agent id. An id prefix is
// enough when only one state starts with it.
func (s *Session) ResolvePeer(id string) (git.UserRef, error) {
	refs := git.NewRefManager(s.Repo.RootPath())
	if st, err := refs.GetUserState(id); err == nil {
		return st, nil
	}
	all, err := refs.ListUserRefs()
	if err != nil {
		return git.UserRef{}, err
	}
	var ids, matches []string
	byID := map[string]git.UserRef{}
	for _, st := range all {
		ids = append(ids, st.UserID)
		byID[st.UserID] = st
		if strings.HasPrefix(st.UserID, id) {
			matches = append(matches, st.UserID)
		}
	}
	sort.Strings(ids)
	sort.Strings(matches)
	switch len(matches) {
	case 1:
		return byID[matches[0]], nil
	case 0:
		if len(ids) == 0 {
			return git.UserRef{}, fmt.Errorf("no published states here; nobody has shared work yet")
		}
		return git.UserRef{}, fmt.Errorf("no published state for %q; known: %s", id, strings.Join(ids, ", "))
	default:
		return git.UserRef{}, fmt.Errorf("%q matches several states: %s", id, strings.Join(matches, ", "))
	}
}

// PeerFile returns peer's published version of path. candidates are the
// checkout-relative spellings to try, in order (a path relative to the
// caller's directory, then to the checkout root); the first one their state
// or its base has wins.
func (s *Session) PeerFile(peer git.UserRef, candidates []string) (PeerFile, error) {
	for _, p := range candidates {
		if content, ok := s.blob(peer.TreeHash, p); ok {
			return PeerFile{State: peer, Path: p, Exists: true, Content: content}, nil
		}
		if peer.BaseCommit != "" {
			if _, ok := s.blob(peer.BaseCommit, p); ok {
				return PeerFile{State: peer, Path: p}, nil
			}
		}
	}
	return PeerFile{}, fmt.Errorf("%s's state has no file %s", peer.UserID, strings.Join(unique(candidates), " or "))
}

// PeerDiff shows peer's published version of path against against (a commit
// or branch), as a unified diff. It is "" when they match.
func (s *Session) PeerDiff(peer git.UserRef, path, against string) (string, error) {
	cmd := exec.Command("git", "diff", "--no-color", "--no-renames", against, peer.TreeHash, "--", path)
	cmd.Dir = s.Repo.RootPath()
	out, err := cmd.Output()
	if err != nil {
		var stderr string
		if exitErr, ok := err.(*exec.ExitError); ok {
			stderr = strings.TrimSpace(string(exitErr.Stderr))
		}
		return "", fmt.Errorf("git diff %s %s: %w %s", against, peer.UserID, err, stderr)
	}
	return string(out), nil
}

// DiffBase returns what `carya show --diff` compares against: the
// integration branch (carya.base, else the main checkout's branch, else the
// default branch), falling back to the peer's own base when it does not
// resolve here.
func (s *Session) DiffBase(peer git.UserRef) (string, error) {
	refs := git.NewRefManager(s.Repo.RootPath())
	if branch := refs.IntegrationBranch(); branch != "" {
		if _, err := refs.ResolveRef(branch); err == nil {
			return branch, nil
		}
	}
	if peer.BaseCommit != "" {
		return peer.BaseCommit, nil
	}
	return "", fmt.Errorf("no base branch to compare %s's state against", peer.UserID)
}

func (s *Session) blob(treeish, path string) ([]byte, bool) {
	spec := treeish + ":" + path
	typ := exec.Command("git", "cat-file", "-t", spec)
	typ.Dir = s.Repo.RootPath()
	if out, err := typ.Output(); err != nil || strings.TrimSpace(string(out)) != "blob" {
		return nil, false
	}
	cmd := exec.Command("git", "cat-file", "blob", spec)
	cmd.Dir = s.Repo.RootPath()
	out, err := cmd.Output()
	if err != nil {
		return nil, false
	}
	return out, true
}

func unique(in []string) []string {
	var out []string
	seen := map[string]bool{}
	for _, s := range in {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}
