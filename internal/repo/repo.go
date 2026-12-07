package repo

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/pean/twine/internal/git"
)

// Repo represents a discovered git repository.
type Repo struct {
	Path   string
	Name   string
	IsBare bool
}

// DirName is the directory name as on disk: Name plus ".git" for bare repos.
func (r *Repo) DirName() string {
	if r.IsBare {
		return r.Name + ".git"
	}
	return r.Name
}

// Icon is the picker icon: a package for bare repos, empty (default) otherwise.
func (r *Repo) Icon() string {
	if r.IsBare {
		return "📦"
	}
	return ""
}

// WorktreeEntry is a single worktree across all repos.
type WorktreeEntry struct {
	Repo   *Repo
	Branch string
	Path   string
}

// ListAllWorktrees returns all worktrees across all repos in baseDirs.
func ListAllWorktrees(baseDirs []string) ([]WorktreeEntry, error) {
	repos, err := FindAll(baseDirs)
	if err != nil {
		return nil, err
	}
	var entries []WorktreeEntry
	for _, r := range repos {
		worktrees, _ := r.ListWorktrees()
		for _, wt := range worktrees {
			entries = append(entries, WorktreeEntry{
				Repo:   r,
				Branch: wt,
				Path:   filepath.Join(r.Path, wt),
			})
		}
	}
	return entries, nil
}

// Find searches baseDirs for a repo named name (bare preferred).
func Find(baseDirs []string, name string) (*Repo, error) {
	name = strings.TrimSuffix(name, ".git")
	for _, base := range baseDirs {
		barePath := filepath.Join(base, name+".git")
		if info, err := os.Stat(barePath); err == nil && info.IsDir() {
			return &Repo{Path: barePath, Name: name, IsBare: true}, nil
		}
		regPath := filepath.Join(base, name)
		if info, err := os.Stat(regPath); err == nil && info.IsDir() {
			return &Repo{Path: regPath, Name: name, IsBare: false}, nil
		}
	}
	return nil, fmt.Errorf("repository %q not found in base dirs", name)
}

// FindAll returns all repos in baseDirs.
// Entries are checked in parallel using stat calls rather than git subprocesses.
func FindAll(baseDirs []string) ([]*Repo, error) {
	var mu sync.Mutex
	var repos []*Repo
	seen := map[string]bool{}

	for _, base := range baseDirs {
		entries, err := os.ReadDir(base)
		if err != nil {
			continue
		}

		var wg sync.WaitGroup
		for _, e := range entries {
			if !e.IsDir() {
				continue
			}
			fullPath := filepath.Join(base, e.Name())
			mu.Lock()
			if seen[fullPath] {
				mu.Unlock()
				continue
			}
			seen[fullPath] = true
			mu.Unlock()

			wg.Add(1)
			go func(name, path string) {
				defer wg.Done()
				var r *Repo
				if strings.HasSuffix(name, ".git") {
					// Bare repos have a HEAD file at their root.
					if _, err := os.Stat(filepath.Join(path, "HEAD")); err == nil {
						r = &Repo{
							Path:   path,
							Name:   strings.TrimSuffix(name, ".git"),
							IsBare: true,
						}
					}
				} else {
					// Regular repos have a .git directory at their root.
					// Linked worktrees (e.g. `git worktree add` siblings) have a
					// .git file pointing back at the main repo instead — skip
					// those so they aren't scanned as independent repos.
					if info, err := os.Stat(filepath.Join(path, ".git")); err == nil && info.IsDir() {
						r = &Repo{Path: path, Name: name, IsBare: false}
					}
				}
				if r != nil {
					mu.Lock()
					repos = append(repos, r)
					mu.Unlock()
				}
			}(e.Name(), fullPath)
		}
		wg.Wait()
	}
	return repos, nil
}

// samePath reports whether a and b refer to the same directory, resolving
// symlinks first (e.g. macOS's /var -> /private/var) since git's worktree
// list may report a resolved path that differs textually from r.Path.
func samePath(a, b string) bool {
	if a == b {
		return true
	}
	ra, err := filepath.EvalSymlinks(a)
	if err != nil {
		return false
	}
	rb, err := filepath.EvalSymlinks(b)
	if err != nil {
		return false
	}
	return ra == rb
}

// IsCheckedOutAtRoot reports whether branch is the branch currently checked
// out at the repo root itself (r.Path) — e.g. a non-bare repo whose main
// working tree has branch checked out, rather than a separate worktree.
// Such a branch cannot be deleted without first switching away from it.
func (r *Repo) IsCheckedOutAtRoot(branch string) bool {
	out, err := git.Run(r.Path, "worktree", "list", "--porcelain")
	if err != nil {
		return false
	}
	var cur string
	for _, line := range strings.Split(out, "\n") {
		if strings.HasPrefix(line, "worktree ") {
			cur = strings.TrimPrefix(line, "worktree ")
		}
		if line == "branch refs/heads/"+branch && samePath(cur, r.Path) {
			return true
		}
	}
	return false
}

// WorktreePathForBranch returns the absolute worktree path registered in git
// for branch, or "" if the branch is not checked out in any worktree.
// This queries git directly rather than inferring the path from the branch name.
func (r *Repo) WorktreePathForBranch(branch string) string {
	out, err := git.Run(r.Path, "worktree", "list", "--porcelain")
	if err != nil {
		return ""
	}
	var cur string
	for _, line := range strings.Split(out, "\n") {
		if strings.HasPrefix(line, "worktree ") {
			cur = strings.TrimPrefix(line, "worktree ")
		}
		if line == "branch refs/heads/"+branch && !samePath(cur, r.Path) {
			return cur
		}
	}
	return ""
}

// ListWorktrees returns branch/worktree names (relative), excluding bare root.
func (r *Repo) ListWorktrees() ([]string, error) {
	out, err := git.Run(r.Path, "worktree", "list", "--porcelain")
	if err != nil {
		return nil, err
	}
	var result []string
	for _, line := range strings.Split(out, "\n") {
		if !strings.HasPrefix(line, "worktree ") {
			continue
		}
		wt := strings.TrimPrefix(line, "worktree ")
		if wt == r.Path {
			continue // skip bare root
		}
		rel, err := filepath.Rel(r.Path, wt)
		if err != nil {
			rel = wt
		}
		if rel != "" && rel != "." {
			result = append(result, rel)
		}
	}
	return result, nil
}

// ListRemoteBranches returns remote branch names (stripped of the "origin/" prefix).
// Both bare and non-bare repos use refs/remotes/origin/ for remote tracking refs.
func (r *Repo) ListRemoteBranches() ([]string, error) {
	out, err := git.Run(
		r.Path, "for-each-ref", "--format=%(refname:short)", "refs/remotes/origin/",
	)
	if err != nil {
		return nil, err
	}
	var result []string
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		name := strings.TrimPrefix(line, "origin/")
		if name == "" || name == "HEAD" || strings.Contains(name, "->") {
			continue
		}
		result = append(result, name)
	}
	return result, nil
}

// ListLocalBranches returns local branch names.
func (r *Repo) ListLocalBranches() ([]string, error) {
	out, err := git.Run(r.Path, "branch")
	if err != nil {
		return nil, err
	}
	var result []string
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		line = strings.TrimPrefix(line, "* ")
		line = strings.TrimPrefix(line, "+ ")
		if line != "" {
			result = append(result, line)
		}
	}
	return result, nil
}

// DefaultBranch returns "main" or "master" by checking remote refs.
func (r *Repo) DefaultBranch() (string, error) {
	remoteBranches, _ := r.ListRemoteBranches()
	for _, b := range remoteBranches {
		if b == "main" {
			return "main", nil
		}
	}
	for _, b := range remoteBranches {
		if b == "master" {
			return "master", nil
		}
	}
	// Try symbolic-ref
	out, err := git.Run(
		r.Path, "symbolic-ref", "refs/remotes/origin/HEAD",
	)
	if err == nil && out != "" {
		parts := strings.Split(out, "/")
		return parts[len(parts)-1], nil
	}
	return "", fmt.Errorf("could not determine default branch")
}

// hasRemoteBranch checks whether origin/$branch exists.
func (r *Repo) hasRemoteBranch(branch string) bool {
	remoteBranches, _ := r.ListRemoteBranches()
	for _, b := range remoteBranches {
		if b == branch {
			return true
		}
	}
	return false
}

// hasLocalBranch checks whether a local branch exists.
func (r *Repo) hasLocalBranch(branch string) bool {
	localBranches, _ := r.ListLocalBranches()
	for _, b := range localBranches {
		if b == branch {
			return true
		}
	}
	return false
}

// AddWorktree creates a worktree for branch. Four cases:
//  1. Remote AND local branch exist → worktree add + set-upstream
//  2. Remote only → worktree add -b from origin/$branch
//  3. Local only → worktree add (no upstream)
//  4. New branch (createNew) → worktree add -b from startPoint
func (r *Repo) AddWorktree(branch, startPoint string, createNew bool) error {
	wtPath := filepath.Join(r.Path, branch)

	if err := os.MkdirAll(filepath.Dir(wtPath), 0o755); err != nil {
		return fmt.Errorf("failed to create worktree parent dir: %w", err)
	}

	hasRemote := r.hasRemoteBranch(branch)
	hasLocal := r.hasLocalBranch(branch)

	if hasRemote && hasLocal {
		if err := git.RunQuiet(
			r.Path, "worktree", "add", wtPath, branch,
		); err != nil {
			return fmt.Errorf("worktree add failed: %w", err)
		}
		// Explicitly set upstream (may not be configured).
		_ = git.RunQuiet(
			r.Path,
			"branch",
			"--set-upstream-to=origin/"+branch,
			branch,
		)
		return nil
	}

	if hasRemote {
		if err := git.RunQuiet(
			r.Path,
			"worktree", "add",
			"-b", branch,
			wtPath,
			"origin/"+branch,
		); err != nil {
			return fmt.Errorf("worktree add failed: %w", err)
		}
		return nil
	}

	if hasLocal {
		if err := git.RunQuiet(
			r.Path, "worktree", "add", wtPath, branch,
		); err != nil {
			return fmt.Errorf("worktree add failed: %w", err)
		}
		return nil
	}

	if createNew {
		if startPoint == "" {
			base, err := r.DefaultBranch()
			if err != nil {
				// Empty repo: no commits, no remote — create an orphan branch.
				if err := git.RunQuiet(
					r.Path,
					"worktree", "add",
					"-b", branch,
					wtPath,
				); err != nil {
					return fmt.Errorf("worktree add failed: %w", err)
				}
				return nil
			}
			// Prefer remote start point.
			if r.hasRemoteBranch(base) {
				startPoint = "origin/" + base
			} else if r.hasLocalBranch(base) {
				startPoint = base
			} else {
				return fmt.Errorf(
					"base branch %q not found (neither remote nor local)",
					base,
				)
			}
		} else {
			// Validate the caller-supplied base.
			base := startPoint
			if r.hasRemoteBranch(base) {
				startPoint = "origin/" + base
			} else if !r.hasLocalBranch(base) {
				return fmt.Errorf(
					"base branch %q not found (neither remote nor local)",
					base,
				)
			}
		}
		if err := git.RunQuiet(
			r.Path,
			"worktree", "add",
			"-b", branch,
			wtPath,
			startPoint,
		); err != nil {
			return fmt.Errorf("worktree add failed: %w", err)
		}
		return nil
	}

	return fmt.Errorf(
		"branch %q not found on remote; use --create to create a new branch",
		branch,
	)
}

// RemoveWorktree removes a worktree with --force.
func (r *Repo) RemoveWorktree(branch string) error {
	wtPath := filepath.Join(r.Path, branch)
	return git.RunQuiet(r.Path, "worktree", "remove", wtPath, "--force")
}

// SetUpstream sets upstream tracking for branch.
func (r *Repo) SetUpstream(branch, upstream string) error {
	return git.RunQuiet(
		r.Path, "branch", "--set-upstream-to="+upstream, branch,
	)
}

// GoneBranches returns branches whose remote tracking ref is "gone".
// A branch is "gone" when it previously tracked a remote branch that has
// since been deleted — for example after a merged pull request is cleaned up.
// Branches that have never been pushed (no upstream configured) are NOT gone
// and will never be returned here.
func (r *Repo) GoneBranches() ([]string, error) {
	out, err := git.Run(r.Path, "branch", "-vv")
	if err != nil {
		return nil, err
	}
	var result []string
	for _, line := range strings.Split(out, "\n") {
		if isGoneBranchLine(line) {
			result = append(result, parseBranchName(line))
		}
	}
	return result, nil
}

// isGoneBranchLine reports whether a "git branch -vv" output line represents a
// branch whose remote tracking ref has been deleted.
//
// git branch -vv produces lines like:
//
//	  feature/foo  abc1234 [origin/feature/foo: gone] commit message
//	* main         def5678 [origin/main] commit message
//	  local-only   ghi9012 commit message
//
// Only the first example is "gone" — the remote branch was deleted.
func isGoneBranchLine(line string) bool {
	return strings.Contains(line, ": gone]")
}

// parseBranchName extracts the branch name from a "git branch -vv" output line.
// git prefixes the currently checked-out branch with "* " and branches that are
// checked out in another worktree with "+ ". All other branches have no prefix.
func parseBranchName(line string) string {
	fields := strings.Fields(line)
	if len(fields) == 0 {
		return ""
	}
	// Skip the "*" or "+" marker to get to the actual branch name.
	if fields[0] == "*" || fields[0] == "+" {
		if len(fields) >= 2 {
			return fields[1]
		}
		return ""
	}
	return fields[0]
}

// Fetch runs git fetch --all -p and prunes stale worktree refs.
func (r *Repo) Fetch() error {
	if err := git.RunQuiet(r.Path, "fetch", "--all", "-p"); err != nil {
		return err
	}
	// Prune stale worktree admin files (equivalent to git worktree prune).
	_ = git.RunQuiet(r.Path, "worktree", "prune")
	return nil
}

// SetupRemoteTracking ensures the named remote has a fetch refspec that maps
// refs/heads/* → refs/remotes/<remote>/* and then fetches.
// A bare clone (both `git clone --bare` and `gh repo clone -- --bare`) does
// not write this refspec, so refs/remotes/<remote>/ is never populated until
// this is called.
func (r *Repo) SetupRemoteTracking(remote string) error {
	refspec := "+refs/heads/*:refs/remotes/" + remote + "/*"
	_ = git.RunQuiet(r.Path, "config", "remote."+remote+".fetch", refspec)
	return r.Fetch()
}
