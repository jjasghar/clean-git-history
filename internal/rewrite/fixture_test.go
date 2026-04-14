package rewrite

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// requireGit skips the test when git is not available.
func requireGit(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not found in PATH; skipping integration fixture")
	}
}

func runGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(),
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_CONFIG_SYSTEM=/dev/null",
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v failed: %v\n%s", args, err, out)
	}
	return string(out)
}

// buildFixtureRepo creates a non-trivial repository: linear commits, merge,
// multiple authors, lightweight and annotated tags, a binary file, and a
// commit whose message contains a pattern (for -scan-messages tests).
func buildFixtureRepo(t *testing.T) string {
	t.Helper()
	requireGit(t)

	root := t.TempDir()
	repo := filepath.Join(root, "repo")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}

	runGit(t, repo, "init")
	runGit(t, repo, "config", "user.name", "Alice Writer")
	runGit(t, repo, "config", "user.email", "alice@example.com")

	writeFile(t, repo, "README.md", "# Demo app\nFor internal use.\n")
	runGit(t, repo, "add", "README.md")
	runGit(t, repo, "commit", "-m", "initial import")
	runGit(t, repo, "branch", "-M", "main")

	appendFile(t, repo, "README.md", "\n# Deploy\npassword=supersecret123\n")
	runGit(t, repo, "add", "README.md")
	runGit(t, repo, "commit", "-m", "add deployment password hint")

	if err := os.MkdirAll(filepath.Join(repo, "configs"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, repo, filepath.Join("configs", "prod.env"),
		"HOST=localhost\nAPI_KEY=sk-test-abcdef\nDEBUG=0\n")
	runGit(t, repo, "add", "configs")
	runGit(t, repo, "commit", "-m", "add prod env"+`

Rollout uses API_KEY= for smoke tests.`)

	if err := os.MkdirAll(filepath.Join(repo, "src", "service"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, repo, filepath.Join("src", "service", "main.go"),
		"package main\n\nconst legacy = \"SECRET_TOKEN_in_code\"\n")
	runGit(t, repo, "add", "src")
	runGit(t, repo, "commit", "-m", "add service skeleton")

	// Bob as author (different from Alice) — should stay unchanged after rewrite.
	writeFile(t, repo, "infra.txt", "monitoring enabled\n")
	cmd := exec.Command("git", "-C", repo, "add", "infra.txt")
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=Bob Maintainer",
		"GIT_AUTHOR_EMAIL=bob@example.com",
		"GIT_COMMITTER_NAME=Bob Maintainer",
		"GIT_COMMITTER_EMAIL=bob@example.com",
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_CONFIG_SYSTEM=/dev/null",
	)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git add/commit bob: %v\n%s", err, out)
	}
	cmd = exec.Command("git", "-C", repo, "commit", "-m", "infra: enable monitoring")
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=Bob Maintainer",
		"GIT_AUTHOR_EMAIL=bob@example.com",
		"GIT_COMMITTER_NAME=Bob Maintainer",
		"GIT_COMMITTER_EMAIL=bob@example.com",
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_CONFIG_SYSTEM=/dev/null",
	)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("bob commit: %v\n%s", err, out)
	}

	runGit(t, repo, "checkout", "-b", "feature")
	writeFile(t, repo, "feature.txt", "FEATURE_BYPASS_KEY=messysecret\n")
	runGit(t, repo, "add", "feature.txt")
	runGit(t, repo, "commit", "-m", "feature: temporary bypass key")

	runGit(t, repo, "checkout", "main")
	appendFile(t, repo, "README.md", "\n## Status\nOn track.\n")
	runGit(t, repo, "add", "README.md")
	runGit(t, repo, "commit", "-m", "docs: status update")

	runGit(t, repo, "merge", "feature", "--no-ff", "-m", "Merge branch 'feature'")

	// Binary-looking file (NUL in sniff window) — scan reports binary_skipped.
	if err := os.MkdirAll(filepath.Join(repo, "assets"), 0o755); err != nil {
		t.Fatal(err)
	}
	bin := []byte("GIF89a\x00\x00\x00fake")
	if err := os.WriteFile(filepath.Join(repo, "assets", "icon.gif"), bin, 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, repo, "add", "assets/icon.gif")
	runGit(t, repo, "commit", "-m", "assets: add icon")

	// Secret only in commit message body (file itself is benign).
	writeFile(t, repo, "release-notes.txt", "See internal wiki for details.\n")
	runGit(t, repo, "add", "release-notes.txt")
	runGit(t, repo, "commit", "-m", "release: prep"+`

This cycle fixes messysecret handling in ops runbooks.`)

	runGit(t, repo, "tag", "v0.5", "HEAD~1")
	runGit(t, repo, "tag", "-a", "v1.0", "-m", "Release v1.0", "HEAD")

	return repo
}

func writeFile(t *testing.T, repo, rel, content string) {
	t.Helper()
	p := filepath.Join(repo, rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func appendFile(t *testing.T, repo, rel, extra string) {
	t.Helper()
	p := filepath.Join(repo, rel)
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, append(b, []byte(extra)...), 0o644); err != nil {
		t.Fatal(err)
	}
}

func textHitCount(r *Report) int {
	n := 0
	for _, h := range r.Hits {
		if h.Kind == "text" {
			n++
		}
	}
	return n
}

func binarySkippedCount(r *Report) int {
	n := 0
	for _, h := range r.Hits {
		if h.Kind == "binary_skipped" {
			n++
		}
	}
	return n
}

func hitPaths(r *Report) map[string]int {
	m := make(map[string]int)
	for _, h := range r.Hits {
		if h.Kind == "text" {
			m[h.Path]++
		}
	}
	return m
}

func gitLogAuthors(t *testing.T, repo string) string {
	t.Helper()
	// Omit hash: rewritten commits change IDs but must keep author metadata.
	out := runGit(t, repo, "log", "--reverse", "--format=%an <%ae>")
	return strings.TrimSpace(out)
}
