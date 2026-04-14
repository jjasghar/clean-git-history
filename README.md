# clean-git-history

Go CLI that scans or rewrites Git history to redact strings from file contents (and optionally commit messages), using a pattern list from a text file or CSV. Author and committer fields are preserved; PGP signatures on rewritten commits are removed because the payload changes.

**Repository:** [github.com/jjasghar/clean-git-history](https://github.com/jjasghar/clean-git-history)

## Install

```bash
go install github.com/jjasghar/clean-git-history/cmd/clean-git-history@latest
```

Or clone and build:

```bash
git clone https://github.com/jjasghar/clean-git-history.git
cd clean-git-history
go build -o clean-git-history ./cmd/clean-git-history/
```

## Usage

Dry run (prints a human-readable report, does not move refs):

```bash
clean-git-history -repo /path/to/repo -patterns patterns.txt
```

Apply rewrite (writes new objects and updates refs—**back up the repo first**):

```bash
clean-git-history -repo /path/to/repo -patterns patterns.txt -apply
```

### Flags

| Flag | Description |
|------|-------------|
| `-repo` | Repository path (default: `.`) |
| `-patterns` | Pattern file: `.txt` (one per line, `#` comments) or `.csv` (first column) |
| `-mode` | `line` (default): whole line containing a pattern becomes the marker; `substring`: replace each match |
| `-marker` | Replacement text (default: `[REDACTED]`) |
| `-scan-messages` | Also redact commit message bodies |
| `-annotate` | If set, append this text after a blank line on commits that had redactions |
| `-tags` | Include tags in reachability and update tag refs after rewrite |
| `-apply` | Perform rewrite (without it, only scan) |

After a successful rewrite, old objects remain until you run something like `git gc --prune=now`. Remotes require a **force push** if you already published the old history.

## Development

```bash
go test ./... -count=1
```

Integration tests in `internal/rewrite` require `git` on `PATH`.

## License

MIT—see [LICENSE](LICENSE).
