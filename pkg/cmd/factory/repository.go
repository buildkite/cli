package factory

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/go-git/go-billy/v5/osfs"
	git "github.com/go-git/go-git/v5"
)

// OpenRepository returns nil outside a Git repository.
func OpenRepository() (*git.Repository, error) {
	_, gitDir := os.LookupEnv("GIT_DIR")
	_, workTree := os.LookupEnv("GIT_WORK_TREE")
	if gitDir || workTree {
		// Git can select a worktree that has no .git entry of its own.
		dir, err := revParse("--absolute-git-dir")
		if err != nil {
			return nil, err
		}
		root, err := revParse("--show-toplevel")
		if err != nil {
			return nil, err
		}
		repo, err := git.PlainOpenWithOptions(dir, &git.PlainOpenOptions{EnableDotGitCommonDir: true})
		if err != nil {
			return nil, err
		}
		return git.Open(repo.Storer, osfs.New(root))
	}

	// go-git walks the parents of the supplied path, which can follow PWD
	// into a different repository when the shell entered through a symlink.
	dir, err := filepath.Abs(".")
	if err != nil {
		return nil, err
	}
	dir, err = filepath.EvalSymlinks(dir)
	if err != nil {
		return nil, err
	}
	repo, err := git.PlainOpenWithOptions(dir, &git.PlainOpenOptions{DetectDotGit: true, EnableDotGitCommonDir: true})
	if err == git.ErrRepositoryNotExists {
		return nil, nil
	}
	return repo, err
}

func revParse(flag string) (string, error) {
	out, err := exec.Command("git", "rev-parse", flag).Output()
	if err != nil {
		return "", fmt.Errorf("git rev-parse %s: %w", flag, err)
	}
	return strings.TrimSuffix(string(out), "\n"), nil
}
