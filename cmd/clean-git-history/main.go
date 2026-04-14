package main

import (
	"flag"
	"fmt"
	"os"
	"strings"

	"github.com/go-git/go-git/v5"

	"github.com/jjasghar/clean-git-history/internal/patterns"
	"github.com/jjasghar/clean-git-history/internal/redact"
	"github.com/jjasghar/clean-git-history/internal/rewrite"
)

func main() {
	repoPath := flag.String("repo", ".", "path to git repository (bare or non-bare)")
	patternsPath := flag.String("patterns", "", "path to pattern list (.txt one per line, or .csv using first column)")
	mode := flag.String("mode", "line", `redaction mode: "line" (replace whole line containing a pattern) or "substring"`)
	marker := flag.String("marker", redact.DefaultMarker, "replacement text")
	scanMessages := flag.Bool("scan-messages", false, "also redact matching text inside commit messages")
	annotate := flag.String("annotate", "", "when set, append this text to commit messages that had redactions (after a blank line)")
	tags := flag.Bool("tags", false, "include annotated/lightweight tags in reachability and update tag refs after rewrite")
	apply := flag.Bool("apply", false, "perform rewrite (without this flag, only scans and prints a report)")
	flag.Parse()

	if args := flag.Args(); len(args) > 0 {
		fmt.Fprintf(os.Stderr, "warning: ignoring extra arguments %q (use -repo for the repository path)\n", args)
	}

	if *patternsPath == "" {
		fmt.Fprintln(os.Stderr, "error: -patterns is required")
		flag.Usage()
		os.Exit(2)
	}

	raw, err := patterns.Load(*patternsPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "patterns: %v\n", err)
		os.Exit(1)
	}
	if len(raw) == 0 {
		fmt.Fprintln(os.Stderr, "error: no patterns loaded from file")
		os.Exit(1)
	}

	var m redact.Mode
	switch strings.ToLower(strings.TrimSpace(*mode)) {
	case "line", "":
		m = redact.ModeLine
	case "substring", "sub":
		m = redact.ModeSubstring
	default:
		fmt.Fprintf(os.Stderr, "error: unknown -mode %q\n", *mode)
		os.Exit(2)
	}

	prep := redact.Prepare(raw, m, *marker)
	opts := rewrite.Options{
		Prepared:     prep,
		ScanMessages: *scanMessages,
		Annotate:     strings.TrimSpace(*annotate),
		IncludeTags:  *tags,
	}

	repo, err := git.PlainOpen(*repoPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "open repository: %v\n", err)
		os.Exit(1)
	}

	if !*apply {
		rep, err := rewrite.Scan(repo, opts)
		if err != nil {
			fmt.Fprintf(os.Stderr, "scan: %v\n", err)
			os.Exit(1)
		}
		if err := rep.WriteHuman(os.Stdout); err != nil {
			fmt.Fprintf(os.Stderr, "report: %v\n", err)
			os.Exit(1)
		}
		if len(rep.Hits) == 0 {
			fmt.Fprintf(os.Stdout, "\nNote: loaded %d pattern(s); scan searches **committed** history only (reachable blobs and optionally commit messages with -scan-messages). Uncommitted files are not scanned. To check whether a string exists in history: git grep -n %q $(git rev-list --all)\n",
				len(raw), firstPatternForHint(raw))
		}
		fmt.Fprintln(os.Stdout, "\nThis was a dry run. Re-run with -apply to rewrite objects and update refs.")
		fmt.Fprintln(os.Stdout, "Make a backup clone first; force-push will be required for remotes.")
		return
	}

	fmt.Fprintln(os.Stderr, "Applying rewrite: new objects will be added to this repository and refs will be updated.")
	rep, err := rewrite.Apply(repo, opts)
	if err != nil {
		fmt.Fprintf(os.Stderr, "apply: %v\n", err)
		os.Exit(1)
	}
	fmt.Fprintln(os.Stderr, "\n--- rewrite report ---")
	if err := rep.WriteHuman(os.Stderr); err != nil {
		fmt.Fprintf(os.Stderr, "report: %v\n", err)
		os.Exit(1)
	}
	fmt.Fprintln(os.Stderr, "\nDone. Run `git gc --prune=now` after verifying to drop unreachable objects.")
}

func init() {
	flag.Usage = func() {
		fmt.Fprintf(os.Stderr, "Usage: %s -patterns <file> [-repo <path>] [options]\n\n", os.Args[0])
		fmt.Fprintf(os.Stderr, "The pattern file lists strings to find inside git history, not files to delete.\n\n")
		flag.PrintDefaults()
	}
}

func firstPatternForHint(raw []string) string {
	if len(raw) == 0 {
		return ""
	}
	return raw[0]
}
