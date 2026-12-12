package wt

import (
	"os"
	"os/exec"
	"strings"
)

// repoEnvVars are the git variables that locate a repository. Inherited from
// a parent git process (the pre-push hook runs inside `git push`), they make
// every child git command operate on the parent's repository regardless of
// its cwd or -C.
var repoEnvVars = []string{
	"GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_COMMON_DIR",
	"GIT_OBJECT_DIRECTORY", "GIT_ALTERNATE_OBJECT_DIRECTORIES",
	"GIT_NAMESPACE", "GIT_PREFIX", "GIT_CEILING_DIRECTORIES",
	"GIT_DISCOVERY_ACROSS_FILESYSTEM",
}

// CleanGitEnv returns env without the repository-locating GIT_ variables
// (issue 207: a leaked GIT_DIR made fixture `git init` reinitialize the main
// repository as bare and `git config` write into it). Identity variables
// such as GIT_AUTHOR_NAME are kept.
func CleanGitEnv(env []string) []string {
	out := make([]string, 0, len(env))
next:
	for _, kv := range env {
		for _, name := range repoEnvVars {
			if strings.HasPrefix(kv, name+"=") {
				continue next
			}
		}
		out = append(out, kv)
	}
	return out
}

// Command is exec.Command with a repository-isolated environment.
func Command(name string, args ...string) *exec.Cmd {
	cmd := exec.Command(name, args...)
	cmd.Env = CleanGitEnv(os.Environ())
	return cmd
}
