package rewrite

import (
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	gogit "github.com/go-git/go-git/v5"

	"github.com/jjasghar/clean-git-history/internal/patterns"
	"github.com/jjasghar/clean-git-history/internal/redact"
)

func TestFixture_Scan_FindsFileSecrets(t *testing.T) {
	repoDir := buildFixtureRepo(t)
	raw, err := patterns.Load(filepath.Join("testdata", "patterns.txt"))
	if err != nil {
		t.Fatal(err)
	}
	prep := redact.Prepare(raw, redact.ModeLine, redact.DefaultMarker)
	repo, err := gogit.PlainOpen(repoDir)
	if err != nil {
		t.Fatal(err)
	}

	rep, err := Scan(repo, Options{Prepared: prep, IncludeTags: false})
	if err != nil {
		t.Fatal(err)
	}

	paths := hitPaths(rep)
	for _, want := range []string{"README.md", "configs/prod.env", "src/service/main.go", "feature.txt"} {
		if paths[want] == 0 {
			t.Errorf("expected at least one text hit for path %q, got paths=%v", want, paths)
		}
	}
	if textHitCount(rep) < 8 {
		t.Fatalf("expected several file hits across history, got text hits=%d (report len=%d)",
			textHitCount(rep), len(rep.Hits))
	}
	if binarySkippedCount(rep) == 0 {
		t.Fatal("expected binary_skipped hits for assets/icon.gif across commits")
	}
	// Without -scan-messages, commit body should not produce COMMIT_MSG hits.
	for _, h := range rep.Hits {
		if h.Path == "COMMIT_MSG" {
			t.Fatalf("unexpected COMMIT_MSG hit without ScanMessages: %+v", h)
		}
	}
}

func TestFixture_Scan_WithCommitMessages(t *testing.T) {
	repoDir := buildFixtureRepo(t)
	raw, err := patterns.Load(filepath.Join("testdata", "patterns.txt"))
	if err != nil {
		t.Fatal(err)
	}
	prep := redact.Prepare(raw, redact.ModeLine, redact.DefaultMarker)
	repo, err := gogit.PlainOpen(repoDir)
	if err != nil {
		t.Fatal(err)
	}

	rep, err := Scan(repo, Options{Prepared: prep, ScanMessages: true, IncludeTags: false})
	if err != nil {
		t.Fatal(err)
	}

	msgHits := 0
	for _, h := range rep.Hits {
		if h.Path == "COMMIT_MSG" {
			msgHits++
		}
	}
	if msgHits < 2 {
		t.Fatalf("expected multiple COMMIT_MSG hits (API_KEY= / messysecret in bodies), got %d", msgHits)
	}
}

func TestFixture_Apply_FilesThenRescanClean(t *testing.T) {
	repoDir := buildFixtureRepo(t)
	raw, err := patterns.Load(filepath.Join("testdata", "patterns.txt"))
	if err != nil {
		t.Fatal(err)
	}
	prep := redact.Prepare(raw, redact.ModeLine, redact.DefaultMarker)
	repo, err := gogit.PlainOpen(repoDir)
	if err != nil {
		t.Fatal(err)
	}

	authorsBefore := gitLogAuthors(t, repoDir)

	_, err = Apply(repo, Options{Prepared: prep, IncludeTags: false})
	if err != nil {
		t.Fatal(err)
	}

	secrets := []string{"supersecret123", "sk-test-abcdef", "SECRET_TOKEN_in_code", "messysecret"}
	for _, s := range secrets {
		// Only follow main: lightweight/annotated tags still point at old objects when -tags was off.
		if err := assertNoStringInReachableBlobs(t, repoDir, "main", s); err != nil {
			t.Error(err)
		}
	}

	repo2, err := gogit.PlainOpen(repoDir)
	if err != nil {
		t.Fatal(err)
	}
	rep2, err := Scan(repo2, Options{Prepared: prep, IncludeTags: false})
	if err != nil {
		t.Fatal(err)
	}
	if textHitCount(rep2) != 0 {
		t.Fatalf("expected no text hits after apply on files, got %d: %+v", textHitCount(rep2), rep2.Hits)
	}

	authorsAfter := gitLogAuthors(t, repoDir)
	if authorsBefore != authorsAfter {
		t.Fatalf("author/committer lines changed:\nbefore:\n%s\n\nafter:\n%s", authorsBefore, authorsAfter)
	}
}

func TestFixture_Apply_WithScanMessagesAndAnnotate(t *testing.T) {
	repoDir := buildFixtureRepo(t)
	raw, err := patterns.Load(filepath.Join("testdata", "patterns.txt"))
	if err != nil {
		t.Fatal(err)
	}
	prep := redact.Prepare(raw, redact.ModeLine, redact.DefaultMarker)
	note := "Redacted via clean-git-history (integration test)"
	repo, err := gogit.PlainOpen(repoDir)
	if err != nil {
		t.Fatal(err)
	}

	_, err = Apply(repo, Options{
		Prepared:     prep,
		ScanMessages: true,
		Annotate:     note,
		IncludeTags:  true,
	})
	if err != nil {
		t.Fatal(err)
	}

	repo2, err := gogit.PlainOpen(repoDir)
	if err != nil {
		t.Fatal(err)
	}
	rep2, err := Scan(repo2, Options{Prepared: prep, ScanMessages: true, IncludeTags: true})
	if err != nil {
		t.Fatal(err)
	}
	if textHitCount(rep2) != 0 {
		t.Fatalf("expected fully clean scan after message redaction, got hits=%+v", rep2.Hits)
	}

	log := runGit(t, repoDir, "log", "--format=%B", "--reverse")
	if !strings.Contains(log, note) {
		t.Fatalf("annotate note not found in log output:\n%s", log)
	}
	if strings.Contains(log, "messysecret") || strings.Contains(log, "supersecret123") {
		t.Fatalf("raw secrets still present in commit messages:\n%s", log)
	}

	for _, s := range []string{"supersecret123", "sk-test-abcdef", "SECRET_TOKEN_in_code", "messysecret"} {
		if err := assertNoStringInReachableBlobs(t, repoDir, "--all", s); err != nil {
			t.Errorf("with tags rewritten, expected no %q in any reachable blob: %v", s, err)
		}
	}
}

func TestFixture_Apply_SubstringMode(t *testing.T) {
	repoDir := buildFixtureRepo(t)
	// Narrow pattern: only replace the token portion inside the line.
	raw := []string{"sk-test-abcdef"}
	prep := redact.Prepare(raw, redact.ModeSubstring, "***")
	repo, err := gogit.PlainOpen(repoDir)
	if err != nil {
		t.Fatal(err)
	}
	_, err = Apply(repo, Options{Prepared: prep, IncludeTags: false})
	if err != nil {
		t.Fatal(err)
	}
	out := runGit(t, repoDir, "show", "HEAD:configs/prod.env")
	if strings.Contains(out, "sk-test-abcdef") {
		t.Fatalf("substring still present: %q", out)
	}
	if !strings.Contains(out, "***") {
		t.Fatalf("expected marker in file, got: %q", out)
	}
}

// assertNoStringInReachableBlobs walks commits reachable from ref (e.g. "main") and checks blob contents.
func assertNoStringInReachableBlobs(t *testing.T, repoDir, ref, needle string) error {
	t.Helper()
	commits := strings.Fields(strings.TrimSpace(runGit(t, repoDir, "rev-list", ref)))
	for _, h := range commits {
		files := strings.Split(strings.TrimSpace(runGit(t, repoDir, "ls-tree", "-r", "--name-only", h)), "\n")
		for _, f := range files {
			if f == "" {
				continue
			}
			show := gitShowObject(t, repoDir, h+":"+f)
			if strings.Contains(show, needle) {
				return &errSecretLeak{commit: h, path: f, needle: needle}
			}
		}
	}
	return nil
}

type errSecretLeak struct {
	commit, path, needle string
}

func (e *errSecretLeak) Error() string {
	return "found " + e.needle + " in " + e.path + " at " + e.commit[:7]
}

func gitShowObject(t *testing.T, repoDir, object string) string {
	t.Helper()
	cmd := exec.Command("git", "-C", repoDir, "show", object)
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	return string(out)
}
