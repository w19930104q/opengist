package git

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/thomiceli/opengist/internal/config"
)

const (
	externalPushName  = "Opengist"
	externalPushEmail = "opengist@localhost"
)

// SyncGistToRemote creates a content-only Git repository and pushes it to
// remoteURL. It intentionally does not clone or export the gist's commits:
// external repositories receive only the current tree and a neutral committer,
// so an Opengist account name, email or the original commit history is not exposed.
func SyncGistToRemote(user, gist, remoteURL string) error {
	sourcePath := RepositoryPath(user, gist)
	tmpPath, err := os.MkdirTemp(TmpRepositoriesPath(), "external-push-")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(tmpPath) }()

	if err := runGit(tmpPath, nil, "init", "."); err != nil {
		return err
	}
	if err := runGit(tmpPath, nil, "remote", "add", "target", remoteURL); err != nil {
		return err
	}
	if err := runGit(tmpPath, nil, "config", "user.name", externalPushName); err != nil {
		return err
	}
	if err := runGit(tmpPath, nil, "config", "user.email", externalPushEmail); err != nil {
		return err
	}

	// Fetch first when the target already has history. This makes the next
	// commit a normal update and preserves unrelated repository metadata outside
	// the gist's working tree. A fresh remote simply has nothing to fetch.
	fetchErr := runGit(tmpPath, nil, "fetch", "--quiet", "target")
	hasRemoteBranch := false
	branch := config.C.GitDefaultBranch
	if fetchErr == nil {
		remoteBranch, err := defaultRemoteBranch(tmpPath, branch)
		if err != nil {
			return err
		}
		if remoteBranch != "" {
			branch = remoteBranch
			hasRemoteBranch = true
		}
	}
	if hasRemoteBranch {
		if err := runGit(tmpPath, nil, "checkout", "--quiet", "-B", branch, "target/"+branch); err != nil {
			return err
		}
		if err := removeFilesExceptGit(tmpPath); err != nil {
			return err
		}
	} else {
		if branch == "" {
			branch = "master"
		}
		if err := runGit(tmpPath, nil, "checkout", "--quiet", "-B", branch); err != nil {
			return err
		}
	}

	if err := exportTree(sourcePath, "HEAD", tmpPath); err != nil {
		return err
	}
	if err := AddAll(filepath.Base(tmpPath)); err != nil {
		return err
	}

	// Git returns status 1 when a content-only sync produces no tree change.
	// The remote is already current in that case, so it is a success.
	if err := runGit(tmpPath, nil, "commit", "-m", "Opengist sync"); err != nil {
		if !strings.Contains(err.Error(), "nothing to commit") {
			return err
		}
	}

	if hasRemoteBranch {
		return runGit(tmpPath, nil, "push", "--force-with-lease", "target", "HEAD:"+branch)
	}
	return runGit(tmpPath, nil, "push", "-u", "target", "HEAD:"+branch)
}

func defaultRemoteBranch(dir, configuredBranch string) (string, error) {
	if configuredBranch != "" {
		if err := runGit(dir, nil, "rev-parse", "--verify", "--quiet", "target/"+configuredBranch); err == nil {
			return configuredBranch, nil
		}
	}

	head, err := gitOutput(dir, "symbolic-ref", "--quiet", "refs/remotes/target/HEAD")
	if err == nil {
		const prefix = "refs/remotes/target/"
		if strings.HasPrefix(string(head), prefix) {
			branch := strings.TrimSpace(strings.TrimPrefix(string(head), prefix))
			if branch != "" {
				return branch, nil
			}
		}
	}

	refs, err := gitOutput(dir, "for-each-ref", "--format=%(refname:strip=3)", "refs/remotes/target")
	if err != nil {
		return "", nil
	}
	for _, line := range strings.Split(string(refs), "\n") {
		branch := strings.TrimSpace(line)
		if branch != "" && branch != "HEAD" {
			return branch, nil
		}
	}
	return "", nil
}

func exportTree(sourcePath, revision, destination string) error {
	entries, err := listTreeObjects(sourcePath, revision)
	if err != nil {
		return err
	}

	for _, entry := range entries {
		mode := entry.mode
		objectType := entry.objectType
		objectID := entry.objectID
		treePath := entry.path
		cleanPath, err := cleanWorkingTreePath(destination, treePath)
		if err != nil {
			return err
		}

		switch objectType {
		case "blob":
			if err := os.MkdirAll(filepath.Dir(cleanPath), 0755); err != nil {
				return err
			}
			content, err := gitOutput(sourcePath, "show", objectID)
			if err != nil {
				return err
			}
			fileMode := os.FileMode(0644)
			if mode == "100755" {
				fileMode = 0755
			}
			if err := os.WriteFile(cleanPath, content, fileMode); err != nil {
				return err
			}
		case "symlink":
			if err := os.MkdirAll(filepath.Dir(cleanPath), 0755); err != nil {
				return err
			}
			content, err := gitOutput(sourcePath, "show", objectID)
			if err != nil {
				return err
			}
			if err := os.WriteFile(cleanPath, content, 0644); err != nil {
				return err
			}
		case "commit":
			// Gists intentionally reject directories in the web editor. A Git
			// submodule is a gitlink in the tree and has no checked-out content;
			// refuse it rather than creating an ambiguous empty directory.
			return fmt.Errorf("submodules are not supported in external push target")
		default:
			return fmt.Errorf("unsupported Git object type %q in %s", objectType, treePath)
		}
	}
	return nil
}

type treeEntry struct {
	mode       string
	objectType string
	objectID   string
	path       string
}

func listTreeObjects(sourcePath, revision string) ([]treeEntry, error) {
	out, err := gitOutput(sourcePath, "ls-tree", "-r", "-z", revision)
	if err != nil {
		return nil, err
	}
	rawEntries := strings.Split(strings.TrimSuffix(string(out), "\x00"), "\x00")
	if len(rawEntries) == 1 && rawEntries[0] == "" {
		return nil, nil
	}
	entries := make([]treeEntry, 0, len(rawEntries))
	for _, raw := range rawEntries {
		entry, err := parseTreeEntry(raw)
		if err != nil {
			return nil, err
		}
		entries = append(entries, entry)
	}
	return entries, nil
}

func parseTreeEntry(raw string) (entry treeEntry, err error) {
	entry.mode, entry.objectType, entry.objectID, entry.path, err = parseTreeEntryFields(raw)
	return entry, err
}

func parseTreeEntryFields(raw string) (mode, objectType, objectID, path string, err error) {
	meta, path, found := strings.Cut(raw, "\t")
	if !found {
		return "", "", "", "", fmt.Errorf("invalid ls-tree entry %q", raw)
	}
	fields := strings.Fields(meta)
	if len(fields) != 3 {
		return "", "", "", "", fmt.Errorf("invalid ls-tree entry %q", raw)
	}
	return fields[0], fields[1], fields[2], path, nil
}

func cleanWorkingTreePath(root, name string) (string, error) {
	cleanName := filepath.Clean(name)
	if filepath.IsAbs(cleanName) || cleanName == "." || cleanName == ".." ||
		strings.HasPrefix(cleanName, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("path %q escapes external push repository", name)
	}
	cleanPath := filepath.Join(root, cleanName)
	rel, err := filepath.Rel(root, cleanPath)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("path %q escapes external push repository", name)
	}
	return cleanPath, nil
}

func runGit(dir string, extraEnv []string, args ...string) error {
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(noPromptGitEnv(), extraEnv...)
	var output bytes.Buffer
	cmd.Stdout = &output
	cmd.Stderr = &output
	if err := cmd.Run(); err != nil {
		message := strings.TrimSpace(output.String())
		if message == "" {
			return err
		}
		return fmt.Errorf("%s: %s", err, message)
	}
	return nil
}

func gitOutput(dir string, args ...string) ([]byte, error) {
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = noPromptGitEnv()
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		message := strings.TrimSpace(stderr.String())
		if message == "" {
			return nil, err
		}
		return nil, fmt.Errorf("%s: %s", err, message)
	}
	return out, nil
}

func noPromptGitEnv() []string {
	return append(os.Environ(),
		"GIT_TERMINAL_PROMPT=0",
		"GCM_INTERACTIVE=never",
		"HOMEBREW_GIT_CONFIG_FILE=/dev/null",
	)
}
