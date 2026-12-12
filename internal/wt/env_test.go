package wt

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCleanGitEnv(t *testing.T) {
	in := []string{
		"PATH=/bin", "HOME=/h",
		"GIT_DIR=/x/.git", "GIT_WORK_TREE=/x", "GIT_INDEX_FILE=/x/i",
		"GIT_COMMON_DIR=/c", "GIT_OBJECT_DIRECTORY=/o",
		"GIT_ALTERNATE_OBJECT_DIRECTORIES=/a", "GIT_NAMESPACE=n",
		"GIT_PREFIX=p/", "GIT_CEILING_DIRECTORIES=/", "GIT_DISCOVERY_ACROSS_FILESYSTEM=1",
		"GIT_AUTHOR_NAME=a", "GIT_COMMITTER_EMAIL=e", "GIT_DIRECT=1",
	}
	got := CleanGitEnv(in)
	want := []string{"PATH=/bin", "HOME=/h", "GIT_AUTHOR_NAME=a", "GIT_COMMITTER_EMAIL=e", "GIT_DIRECT=1"}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("CleanGitEnv = %v, want %v", got, want)
	}
}

// TestInitTestRepoIgnoresInheritedGitDir pins issue 207: with GIT_DIR
// pointing at repo A, fixture setup elsewhere must not touch A.
func TestInitTestRepoIgnoresInheritedGitDir(t *testing.T) {
	a, b := t.TempDir(), t.TempDir()
	if err := InitTestRepo(a); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_DIR", filepath.Join(a, ".git"))
	if err := InitTestRepo(b); err != nil {
		t.Fatal(err)
	}
	if v, _ := git(a, "config", "--get", "core.bare"); v == "true" {
		t.Fatalf("repo A became bare")
	}
	if v, _ := git(a, "config", "--get", "user.name"); v != "spectackle-test" {
		t.Fatalf("repo A user.name = %q", v)
	}
	if _, err := os.Stat(filepath.Join(b, ".git")); err != nil {
		t.Fatalf("repo B not initialized: %v", err)
	}
	if v, _ := git(b, "rev-parse", "--is-bare-repository"); v != "false" {
		t.Fatalf("repo B bare = %q", v)
	}
}
