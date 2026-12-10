package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"testing"
	"time"

	"github.com/spf13/viper"
)

func TestFilterReposByFilterFlag(t *testing.T) {

	repos := []repoItem{
		{path: "/work/foo"},
		{path: "/work/bar"},
		{path: "/work/bazqux"},
	}

	type tc struct {
		name     string
		filter   string
		expected []string
	}

	cases := []tc{
		{
			name:     "empty filter returns all",
			filter:   "",
			expected: []string{"/work/foo", "/work/bar", "/work/bazqux"},
		},
		{
			name:     "simple include (foo)",
			filter:   "foo",
			expected: []string{"/work/foo"},
		},
		{
			name:     "simple include (baz)",
			filter:   "baz",
			expected: []string{"/work/bazqux"},
		},
		{
			name:     "simple exclude (!bar)",
			filter:   "!bar",
			expected: []string{"/work/foo", "/work/bazqux"},
		},
		{
			name:     "multiple excludes (!bar, !baz)",
			filter:   "!bar, !baz",
			expected: []string{"/work/foo"},
		},
		{
			name:     "multiple includes (bar, baz)",
			filter:   "bar, baz",
			expected: []string{"/work/bar", "/work/bazqux"},
		},
		{
			name:     "include with exclude (baz, !qux)",
			filter:   "baz, !qux",
			expected: []string{},
		},
		{
			name:     "case insensitive matching (FOO)",
			filter:   "FOO",
			expected: []string{"/work/foo"},
		},
		{
			name:     "whitespace handling ( bar , baz )",
			filter:   " bar , baz ",
			expected: []string{"/work/bar", "/work/bazqux"},
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Cleanup(func() { viper.Reset() })

			viper.Set(fFilter, c.filter)

			filtered := filterReposByFilterFlag(repos)

			// Convert to string slice
			got := make([]string, 0, len(filtered))
			for _, r := range filtered {
				got = append(got, r.path)
			}

			if !reflect.DeepEqual(got, c.expected) {
				t.Fatalf("filter=%q\nexpected: %v\n     got: %v", c.filter, c.expected, got)
			}
		})
	}
}

func TestIsMain(t *testing.T) {
	tests := []struct {
		name   string
		branch string
		want   bool
	}{
		{
			name:   "master branch",
			branch: "master",
			want:   true,
		},
		{
			name:   "main branch",
			branch: "main",
			want:   true,
		},
		{
			name:   "feature branch",
			branch: "feature/new-thing",
			want:   false,
		},
		{
			name:   "empty branch",
			branch: "",
			want:   false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := rowItem{branch: tt.branch}
			if got := r.isMain(); got != tt.want {
				t.Errorf("rowItem.isMain() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestIsDirty(t *testing.T) {
	tests := []struct {
		name string
		row  rowItem
		want bool
	}{
		{
			name: "no changes",
			row:  rowItem{},
			want: false,
		},
		{
			name: "has changes",
			row:  rowItem{added: 1, modified: 1, deleted: 1},
			want: true,
		},
		{
			name: "single file changed",
			row:  rowItem{modified: 1},
			want: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := tt.row
			if got := r.isDirty(); got != tt.want {
				t.Errorf("rowItem.isDirty() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestShow(t *testing.T) {
	tests := []struct {
		name string
		row  rowItem
		all  bool
		want bool
	}{
		{
			name: "clean main branch, all=false",
			row: rowItem{
				branch:  "main",
				updated: false,
				error:   nil,
			},
			all:  false,
			want: false,
		},
		{
			name: "clean main branch, all=true",
			row: rowItem{
				branch:  "main",
				updated: false,
				error:   nil,
			},
			all:  true,
			want: true,
		},
		{
			name: "dirty main branch",
			row: rowItem{
				branch:   "main",
				modified: 3,
				updated:  false,
				error:    nil,
			},
			all:  false,
			want: true,
		},
		{
			name: "clean feature branch",
			row: rowItem{
				branch:  "feature/test",
				updated: false,
				error:   nil,
			},
			all:  false,
			want: true,
		},
		{
			name: "clean main branch with updates",
			row: rowItem{
				branch:  "main",
				updated: true,
				error:   nil,
			},
			all:  false,
			want: true,
		},
		{
			name: "clean main branch with skipped pull",
			row: rowItem{
				branch:  "main",
				updated: false,
				skipped: skipDiverged,
				error:   nil,
			},
			all:  false,
			want: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Cleanup(func() { viper.Reset() })

			viper.Set(fAll, tt.all)
			if got := tt.row.show(); got != tt.want {
				t.Errorf("rowItem.show() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestScanAllDirs(t *testing.T) {
	t.Cleanup(func() { viper.Reset() })

	// Create a temp directory structure with nested git repos
	tmpDir := t.TempDir()

	// Create a git repo at depth 1
	repo1 := filepath.Join(tmpDir, "repo1")
	os.MkdirAll(filepath.Join(repo1, ".git"), 0o755)
	os.WriteFile(filepath.Join(repo1, ".git", "index"), []byte("fake index"), 0o644)

	// Create a non-repo dir with a nested git repo at depth 2
	org := filepath.Join(tmpDir, "org")
	repo2 := filepath.Join(org, "repo2")
	os.MkdirAll(filepath.Join(repo2, ".git"), 0o755)
	os.WriteFile(filepath.Join(repo2, ".git", "index"), []byte("fake index data"), 0o644)

	// Create a deeply nested repo at depth 3 (should be excluded at maxdepth=2)
	deep := filepath.Join(org, "sub", "repo3")
	os.MkdirAll(filepath.Join(deep, ".git"), 0o755)
	os.WriteFile(filepath.Join(deep, ".git", "index"), []byte("x"), 0o644)

	viper.Set(fMaxdepth, 2)

	repos := scanAllDirs(tmpDir, 1)

	paths := make(map[string]bool)
	for _, r := range repos {
		paths[r.path] = true
	}

	if !paths[repo1] {
		t.Errorf("expected repo1 at %s to be found", repo1)
	}
	if !paths[repo2] {
		t.Errorf("expected repo2 at %s to be found", repo2)
	}
	if paths[deep] {
		t.Errorf("expected repo3 at %s to be excluded (depth > maxdepth)", deep)
	}
	if len(repos) != 2 {
		t.Errorf("expected 2 repos, got %d", len(repos))
	}
}

func TestScanAllDirsInvalidDir(t *testing.T) {
	repos := scanAllDirs("/nonexistent/path/that/does/not/exist", 1)
	if len(repos) != 0 {
		t.Errorf("expected 0 repos for invalid dir, got %d", len(repos))
	}
}

// initTestRepo creates a minimal git repo in a temp directory and returns the path.
func initTestRepo(t *testing.T) string {

	t.Helper()
	dir := t.TempDir()

	cmds := [][]string{
		{"git", "init"},
		{"git", "config", "user.email", "test@test.com"},
		{"git", "config", "user.name", "Test"},
	}
	for _, args := range cmds {
		cmd := exec.Command(args[0], args[1:]...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("failed to run %v: %v\n%s", args, err, out)
		}
	}

	// Create an initial commit so HEAD exists
	testFile := filepath.Join(dir, "file.txt")
	os.WriteFile(testFile, []byte("hello"), 0o644)

	cmds = [][]string{
		{"git", "add", "."},
		{"git", "commit", "-m", "initial"},
	}
	for _, args := range cmds {
		cmd := exec.Command(args[0], args[1:]...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("failed to run %v: %v\n%s", args, err, out)
		}
	}

	return dir
}

// runGit runs a git command in dir and fails the test on error.
func runGit(t *testing.T, dir string, args ...string) {

	t.Helper()

	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("failed to run git %v: %v\n%s", args, err, out)
	}
}

func TestGitPullEmptyRemote(t *testing.T) {

	tmp := t.TempDir()
	bare := filepath.Join(tmp, "bare.git")
	clone := filepath.Join(tmp, "clone")

	runGit(t, tmp, "init", "--bare", bare)
	runGit(t, tmp, "clone", bare, clone)

	updated, skipped, err := gitPull(rowItem{path: clone})
	if err != nil {
		t.Fatalf("expected no error pulling a clone of an empty remote, got: %v", err)
	}
	if updated {
		t.Error("expected updated=false for an empty remote")
	}
	if skipped != "" {
		t.Errorf("expected no skip reason for an empty remote, got %q", skipped)
	}
}

// initBareAndClones creates a bare repo with an initial commit and two clones of it.
func initBareAndClones(t *testing.T) (bare, cloneA, cloneB string) {

	t.Helper()

	src := initTestRepo(t)

	tmp := t.TempDir()
	bare = filepath.Join(tmp, "bare.git")
	cloneA = filepath.Join(tmp, "cloneA")
	cloneB = filepath.Join(tmp, "cloneB")

	runGit(t, tmp, "clone", "--bare", src, bare)
	runGit(t, tmp, "clone", bare, cloneA)
	runGit(t, tmp, "clone", bare, cloneB)

	for _, clone := range []string{cloneA, cloneB} {
		runGit(t, clone, "config", "user.email", "test@test.com")
		runGit(t, clone, "config", "user.name", "Test")
	}

	return bare, cloneA, cloneB
}

// commitAndPush writes a file in dir, commits it, and pushes to origin.
func commitAndPush(t *testing.T, dir, file, content string) {

	t.Helper()

	if err := os.WriteFile(filepath.Join(dir, file), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, dir, "add", ".")
	runGit(t, dir, "commit", "-m", "change "+file)
	runGit(t, dir, "push")
}

func TestGitPullDirtyNonOverlapping(t *testing.T) {

	_, cloneA, cloneB := initBareAndClones(t)

	// Upstream change to a file cloneB has not touched
	commitAndPush(t, cloneA, "other.txt", "upstream")

	// Local uncommitted change to a different file
	if err := os.WriteFile(filepath.Join(cloneB, "file.txt"), []byte("local edit"), 0o644); err != nil {
		t.Fatal(err)
	}

	updated, skipped, err := gitPull(rowItem{path: cloneB})
	if err != nil {
		t.Fatalf("expected dirty repo with non-overlapping upstream change to pull, got: %v", err)
	}
	if skipped != "" {
		t.Errorf("expected no skip reason, got %q", skipped)
	}
	if !updated {
		t.Error("expected updated=true after pulling upstream change")
	}

	// Local change must survive the pull
	b, _ := os.ReadFile(filepath.Join(cloneB, "file.txt"))
	if string(b) != "local edit" {
		t.Errorf("expected local change preserved, got %q", b)
	}
}

func TestGitPullSkipsOverlappingLocalChanges(t *testing.T) {

	_, cloneA, cloneB := initBareAndClones(t)

	// Upstream change to the same file cloneB has modified locally
	commitAndPush(t, cloneA, "file.txt", "upstream edit")

	if err := os.WriteFile(filepath.Join(cloneB, "file.txt"), []byte("local edit"), 0o644); err != nil {
		t.Fatal(err)
	}

	updated, skipped, err := gitPull(rowItem{path: cloneB})
	if err != nil {
		t.Fatalf("expected overlapping local changes to skip, not error, got: %v", err)
	}
	if skipped != skipLocalChanges {
		t.Errorf("expected skip reason %q, got %q", skipLocalChanges, skipped)
	}
	if updated {
		t.Error("expected updated=false when pull is skipped")
	}

	// Repo must be left untouched
	b, _ := os.ReadFile(filepath.Join(cloneB, "file.txt"))
	if string(b) != "local edit" {
		t.Errorf("expected local change preserved, got %q", b)
	}
}

func TestGitPullSkipsOverlappingUntrackedFile(t *testing.T) {

	_, cloneA, cloneB := initBareAndClones(t)

	// Upstream adds a file that exists untracked in cloneB
	commitAndPush(t, cloneA, "new.txt", "upstream")

	if err := os.WriteFile(filepath.Join(cloneB, "new.txt"), []byte("local untracked"), 0o644); err != nil {
		t.Fatal(err)
	}

	updated, skipped, err := gitPull(rowItem{path: cloneB})
	if err != nil {
		t.Fatalf("expected overlapping untracked file to skip, not error, got: %v", err)
	}
	if skipped != skipUntracked {
		t.Errorf("expected skip reason %q, got %q", skipUntracked, skipped)
	}
	if updated {
		t.Error("expected updated=false when pull is skipped")
	}

	b, _ := os.ReadFile(filepath.Join(cloneB, "new.txt"))
	if string(b) != "local untracked" {
		t.Errorf("expected untracked file preserved, got %q", b)
	}
}

func TestGitPullSkipsDivergedBranch(t *testing.T) {

	_, cloneA, cloneB := initBareAndClones(t)

	// Upstream and local commits touch different files, so a merge would
	// succeed — but it would not be a fast-forward, so we skip it
	commitAndPush(t, cloneA, "upstream.txt", "upstream")

	if err := os.WriteFile(filepath.Join(cloneB, "local.txt"), []byte("local"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, cloneB, "add", ".")
	runGit(t, cloneB, "commit", "-m", "local commit")

	updated, skipped, err := gitPull(rowItem{path: cloneB})
	if err != nil {
		t.Fatalf("expected diverged branch to skip, not error, got: %v", err)
	}
	if skipped != skipDiverged {
		t.Errorf("expected skip reason %q, got %q", skipDiverged, skipped)
	}
	if updated {
		t.Error("expected updated=false when pull is skipped")
	}
}

func TestGitPullDeletedRemoteBranch(t *testing.T) {

	src := initTestRepo(t)

	tmp := t.TempDir()
	bare := filepath.Join(tmp, "bare.git")
	clone := filepath.Join(tmp, "clone")

	runGit(t, tmp, "clone", "--bare", src, bare)
	runGit(t, tmp, "clone", bare, clone)

	branch, _, err := gitBranch(clone)
	if err != nil {
		t.Fatalf("gitBranch: %v", err)
	}

	// Delete the branch on the remote (move HEAD off it first)
	runGit(t, bare, "symbolic-ref", "HEAD", "refs/heads/gone")
	runGit(t, bare, "branch", "-D", branch)

	_, _, err = gitPull(rowItem{path: clone})
	if err == nil {
		t.Fatal("expected an error pulling when the remote branch was deleted")
	}
	if err.Error() != "Remote branch does not exist" {
		t.Errorf("expected 'Remote branch does not exist', got: %v", err)
	}
}

func TestProcessRepoPullsDirtyRepo(t *testing.T) {

	t.Cleanup(func() { viper.Reset() })
	viper.Set(fPull, true)

	_, cloneA, cloneB := initBareAndClones(t)

	// Upstream change to a file cloneB has not touched
	commitAndPush(t, cloneA, "other.txt", "upstream")

	// Local uncommitted change to a different file
	if err := os.WriteFile(filepath.Join(cloneB, "file.txt"), []byte("local edit"), 0o644); err != nil {
		t.Fatal(err)
	}

	row := processRepo(cloneB, noopReporter{})
	if row.error != nil {
		t.Fatalf("processRepo: %v", row.error)
	}
	if !row.updated {
		t.Error("expected a dirty repo with a non-overlapping upstream change to be pulled")
	}
	if row.skipped != "" {
		t.Errorf("expected no skip reason, got %q", row.skipped)
	}
}

func TestProcessRepoRecordsSkipReason(t *testing.T) {

	t.Cleanup(func() { viper.Reset() })
	viper.Set(fPull, true)

	_, cloneA, cloneB := initBareAndClones(t)

	// Upstream change to the same file cloneB has modified locally
	commitAndPush(t, cloneA, "file.txt", "upstream edit")

	if err := os.WriteFile(filepath.Join(cloneB, "file.txt"), []byte("local edit"), 0o644); err != nil {
		t.Fatal(err)
	}

	row := processRepo(cloneB, noopReporter{})
	if row.error != nil {
		t.Fatalf("processRepo: %v", row.error)
	}
	if row.updated {
		t.Error("expected updated=false when pull is skipped")
	}
	if row.skipped != skipLocalChanges {
		t.Errorf("expected skip reason %q, got %q", skipLocalChanges, row.skipped)
	}
}

func TestGitDiff(t *testing.T) {

	dir := initTestRepo(t)

	// Clean repo should have no counts
	added, modified, deleted, err := gitDiff(dir)
	if err != nil {
		t.Fatalf("gitDiff on clean repo: %v", err)
	}
	if added != 0 || modified != 0 || deleted != 0 {
		t.Errorf("expected zero counts on clean repo, got +%d ~%d -%d", added, modified, deleted)
	}

	// One modified, one added, one deleted file
	os.WriteFile(filepath.Join(dir, "file.txt"), []byte("modified"), 0o644)
	os.WriteFile(filepath.Join(dir, "new.txt"), []byte("new"), 0o644)

	added, modified, deleted, err = gitDiff(dir)
	if err != nil {
		t.Fatalf("gitDiff on dirty repo: %v", err)
	}
	if added != 1 || modified != 1 || deleted != 0 {
		t.Errorf("expected +1 ~1 -0, got +%d ~%d -%d", added, modified, deleted)
	}
}

func TestGitBranch(t *testing.T) {

	dir := initTestRepo(t)

	branch, _, err := gitBranch(dir)
	if err != nil {
		t.Fatalf("gitBranch: %v", err)
	}

	// Default branch may be "main" or "master" depending on git config
	if branch != "main" && branch != "master" {
		t.Errorf("expected main or master, got %q", branch)
	}
}

func TestGitBranchDetachedHead(t *testing.T) {

	dir := initTestRepo(t)

	// Detach HEAD
	cmd := exec.Command("git", "checkout", "--detach")
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git checkout --detach: %v\n%s", err, out)
	}

	branch, _, err := gitBranch(dir)
	if err != nil {
		t.Fatalf("gitBranch on detached HEAD: %v", err)
	}

	// In detached HEAD, .git/HEAD contains a commit hash (40 hex chars), not a branch ref
	if len(branch) != 40 {
		t.Errorf("expected 40-char commit hash for detached HEAD, got %q (len=%d)", branch, len(branch))
	}
}

func TestConcurrencyDefaultsToCPUCores(t *testing.T) {

	cores := runtime.NumCPU()

	tests := []struct {
		name    string
		pull    bool
		workers int
		want    int
	}{
		{"status reads one per core", false, 0, cores},
		{"pulls two per core", true, 0, 2 * cores},
		{"explicit workers win", true, 3, 3},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Cleanup(func() { viper.Reset() })
			viper.Set(fPull, tt.pull)
			if tt.workers > 0 {
				viper.Set(fWorkers, tt.workers)
			}
			if got := concurrency(); got != tt.want {
				t.Errorf("concurrency() = %d, want %d", got, tt.want)
			}
		})
	}

	if got := cap(statusSem); got != cores {
		t.Errorf("status semaphore holds %d, want %d (one per core)", got, cores)
	}
}

func TestReadersFlagSetsStatusConcurrency(t *testing.T) {

	t.Cleanup(func() { viper.Reset() })
	old := statusSem
	t.Cleanup(func() { statusSem = old })

	viper.Set(fReaders, 3)

	if got := concurrency(); got != 3 {
		t.Errorf("concurrency() = %d, want 3", got)
	}

	pullRepos(nil, noopReporter{})

	if got := cap(statusSem); got != 3 {
		t.Errorf("status semaphore holds %d, want 3", got)
	}
}

// A git command stopped by the timeout must not leave its lock files behind, or every later
// git command in that repo fails until they are removed by hand. git commit -a holds index.lock
// while its pre-commit hook runs, so a hook that outlives the timeout stops it mid-lock.
func TestGitCmdTimeoutReleasesLocks(t *testing.T) {

	dir := initTestRepo(t)

	hook := filepath.Join(dir, ".git", "hooks", "pre-commit")
	if err := os.WriteFile(hook, []byte("#!/bin/sh\nsleep 30\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(dir, "file.txt"), []byte("changed"), 0o644)

	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()

	if err := gitCmd(ctx, "-C", dir, "commit", "-a", "-m", "slow").Run(); err == nil {
		t.Fatal("expected the commit to be stopped by the timeout")
	}

	if _, err := os.Stat(filepath.Join(dir, ".git", "index.lock")); err == nil {
		t.Error("index.lock was left behind after the timeout")
	}
}

func TestGitPullTimeoutDoesNotStopCheckout(t *testing.T) {

	_, cloneA, cloneB := initBareAndClones(t)

	// Each .slow file takes 2s to check out, longer than the shortened timeout
	attrs := filepath.Join(cloneB, ".git", "info", "attributes")
	if err := os.MkdirAll(filepath.Dir(attrs), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(attrs, []byte("*.slow filter=slow\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, cloneB, "config", "filter.slow.smudge", "sleep 2; cat")

	commitAndPush(t, cloneA, "a.slow", "a")

	old := gitTimeout
	gitTimeout = time.Second
	t.Cleanup(func() { gitTimeout = old })

	updated, skipped, err := gitPull(rowItem{path: cloneB})
	if err != nil {
		t.Fatalf("expected the pull to finish its checkout, got: %v", err)
	}
	if skipped != "" || !updated {
		t.Errorf("expected updated=true and no skip reason, got updated=%v skipped=%q", updated, skipped)
	}

	out, err := exec.Command("git", "-C", cloneB, "status", "--porcelain").Output()
	if err != nil {
		t.Fatal(err)
	}
	if len(out) != 0 {
		t.Errorf("expected a clean working tree after the pull, got:\n%s", out)
	}
}
