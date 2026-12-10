package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"time"
)

// gitTimeout limits each git command that can wait on the network or a lock.
// A variable so tests can shorten it
var gitTimeout = 10 * time.Second

// gitCmd runs git in its own session so a timeout also stops ssh, whose orphan
// would hold the output pipes open; with no tty ssh fails instead of prompting.
// The timeout sends SIGTERM so git removes its lock files on the way out; SIGKILL
// would leave them and break every later git command in the repo
func gitCmd(ctx context.Context, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM) }
	cmd.WaitDelay = time.Second
	return cmd
}

// gitDiff counts the new/changed/deleted files in the repo
func gitDiff(repoPath string) (added, modified, deleted int, err error) {

	ctx, cancel := context.WithTimeout(context.Background(), gitTimeout)
	defer cancel()

	b, err := gitCmd(ctx, "--no-optional-locks", "-C", repoPath, "status", "--porcelain").Output()
	if err != nil {
		return 0, 0, 0, err
	}

	for line := range bytes.SplitSeq(bytes.TrimSpace(b), []byte("\n")) {
		if len(line) < 2 {
			continue
		}
		status := string(line[:2])
		if status == "??" {
			added++
			continue
		}
		if strings.ContainsAny(status, "A") {
			added++
		}
		if strings.ContainsAny(status, "D") {
			deleted++
		}
		if strings.ContainsAny(status, "M") || strings.ContainsAny(status, "C") || strings.ContainsAny(status, "U") || strings.ContainsAny(status, "T") {
			modified++
		}
		if strings.ContainsAny(status, "R") {
			added++
			deleted++
		}
	}

	return added, modified, deleted, nil
}

// gitBranch gets the branch name and whether it is detached
func gitBranch(pathx string) (string, bool, error) {

	ctx, cancel := context.WithTimeout(context.Background(), gitTimeout)
	defer cancel()

	b, err := gitCmd(ctx, "-C", pathx, "branch", "--show-current").Output()
	if err != nil {
		return "", false, err
	}

	branch := string(bytes.TrimSpace(b))
	if branch != "" {
		return branch, false, nil
	}

	// Fallback for detached HEAD
	b, _ = gitCmd(ctx, "-C", pathx, "rev-parse", "HEAD").Output()
	return string(bytes.TrimSpace(b)), true, nil
}

// Reasons a pull was skipped because git refused to fast-forward safely
const (
	skipLocalChanges = "local changes"
	skipUntracked    = "untracked files"
	skipDiverged     = "diverged"
)

// gitPull fast-forwards the repo if git can do so without touching local
// changes, returning whether files were pulled down or why it was skipped.
// Only the fetch has a timeout: stopping the merge part way leaves the working
// tree with some of the new files while HEAD and the index stay on the old
// commit, and those files then show as local changes
func gitPull(row rowItem) (updated bool, skipped string, err error) {

	remote, merge, ok := gitUpstream(row.path)
	if !ok {
		//goland:noinspection GoErrorStringFormat
		return false, "", errors.New("No upstream branch")
	}

	ctx, cancel := context.WithTimeout(context.Background(), gitTimeout)
	defer cancel()

	_, err = gitCmd(ctx, "-C", row.path, "fetch", remote, merge).Output()

	if ctx.Err() != nil {
		return false, "", fmt.Errorf("timed out after %s", gitTimeout)
	}

	if exitError, ok := errors.AsType[*exec.ExitError](err); ok {
		stderr := string(exitError.Stderr)
		if strings.Contains(stderr, "couldn't find remote ref") {
			if !hasLocalCommits(row.path) {
				// Cloned from an empty remote, nothing to pull
				return false, "", nil
			}
			//goland:noinspection GoErrorStringFormat
			return false, "", errors.New("Remote branch does not exist")
		}
		if strings.TrimSpace(stderr) == "" {
			return false, "", err
		}
		return false, "", errors.New(stderr)
	} else if err != nil {
		return false, "", err
	}

	b, err := gitCmd(context.Background(), "-C", row.path, "merge", "--ff-only", "FETCH_HEAD").Output()

	if exitError, ok := errors.AsType[*exec.ExitError](err); ok {
		stderr := string(exitError.Stderr)
		switch {
		case strings.Contains(stderr, "Your local changes to the following files would be overwritten"):
			return false, skipLocalChanges, nil
		case strings.Contains(stderr, "untracked working tree files would be overwritten"):
			return false, skipUntracked, nil
		case strings.Contains(stderr, "Not possible to fast-forward"):
			return false, skipDiverged, nil
		}
		if strings.TrimSpace(stderr) == "" {
			return false, "", err
		}
		return false, "", errors.New(stderr)
	} else if err != nil {
		return false, "", err
	}

	b = bytes.TrimSpace(b)

	if string(b) == "Already up to date." {
		return false, "", nil
	}
	return strings.Contains(string(b), "changed"), "", nil
}

// gitUpstream gets the remote and remote ref that the checked out branch pulls from
func gitUpstream(repoPath string) (remote, merge string, ok bool) {

	ctx, cancel := context.WithTimeout(context.Background(), gitTimeout)
	defer cancel()

	b, err := gitCmd(ctx, "-C", repoPath, "symbolic-ref", "-q", "--short", "HEAD").Output()
	if err != nil {
		return "", "", false
	}
	branch := string(bytes.TrimSpace(b))

	r, err := gitCmd(ctx, "-C", repoPath, "config", "--get", "branch."+branch+".remote").Output()
	if err != nil {
		return "", "", false
	}
	m, err := gitCmd(ctx, "-C", repoPath, "config", "--get", "branch."+branch+".merge").Output()
	if err != nil {
		return "", "", false
	}

	remote, merge = string(bytes.TrimSpace(r)), string(bytes.TrimSpace(m))
	return remote, merge, remote != "" && merge != ""
}

// hasLocalCommits reports whether HEAD points at a commit (false in a clone of an empty repo)
func hasLocalCommits(repoPath string) bool {

	ctx, cancel := context.WithTimeout(context.Background(), gitTimeout)
	defer cancel()

	return gitCmd(ctx, "-C", repoPath, "rev-parse", "--verify", "-q", "HEAD").Run() == nil
}
