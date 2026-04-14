package rewrite

import (
	"bytes"
	"fmt"
	"io"
	"path"
	"slices"
	"strings"

	"github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/filemode"
	"github.com/go-git/go-git/v5/plumbing/object"
	"github.com/go-git/go-git/v5/plumbing/storer"

	"github.com/jjasghar/clean-git-history/internal/redact"
)

// Options configures scan and rewrite behavior.
type Options struct {
	Prepared     *redact.Prepared
	ScanMessages bool
	// Annotate is appended to commit messages (after a blank line) when non-empty
	// and the commit had redactions. Example: "Redacted via clean-git-history".
	Annotate string
	// IncludeTags updates refs/tags/* after rewriting commits.
	IncludeTags bool
}

// Hit records a single redaction opportunity (scan) or performed change (report).
type Hit struct {
	Commit plumbing.Hash
	Path   string // repository-relative path, or "COMMIT_MSG"
	Kind   string // "text" | "binary_skipped" | "submodule_skipped"
	Detail string // short human-readable summary
}

// Report aggregates hits for human review.
type Report struct {
	Hits []Hit
}

func (r *Report) WriteHuman(w io.Writer) error {
	if len(r.Hits) == 0 {
		_, err := fmt.Fprintln(w, "No matches found. Nothing would change.")
		return err
	}
	_, err := fmt.Fprintf(w, "Summary: %d finding(s)\n\n", len(r.Hits))
	if err != nil {
		return err
	}
	cur := plumbing.ZeroHash
	for _, h := range r.Hits {
		if h.Commit != cur {
			cur = h.Commit
			_, err = fmt.Fprintf(w, "--- commit %s ---\n", h.Commit.String()[:7])
			if err != nil {
				return err
			}
		}
		_, err = fmt.Fprintf(w, "  [%s] %s\n      %s\n", h.Kind, h.Path, h.Detail)
		if err != nil {
			return err
		}
	}
	return nil
}

// Scan walks reachable history and records every place patterns would apply.
func Scan(repo *git.Repository, opts Options) (*Report, error) {
	tips, err := reachableTips(repo, opts.IncludeTags)
	if err != nil {
		return nil, err
	}
	rep := &Report{}
	seen := map[plumbing.Hash]bool{}
	for _, start := range tips {
		iter := object.NewCommitPreorderIter(start, seen, nil)
		err := iter.ForEach(func(c *object.Commit) error {
			if err := scanTree(repo, opts.Prepared, c.Hash, c.TreeHash, "", rep); err != nil {
				return err
			}
			if opts.ScanMessages {
				if _, ch := opts.Prepared.Apply([]byte(c.Message)); ch {
					rep.Hits = append(rep.Hits, Hit{
						Commit: c.Hash,
						Path:   "COMMIT_MSG",
						Kind:   "text",
						Detail: summarizeMessage(c.Message),
					})
				}
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	return rep, nil
}

func summarizeMessage(msg string) string {
	line := strings.Split(strings.TrimSpace(msg), "\n")[0]
	if len(line) > 100 {
		return line[:100] + "…"
	}
	if line == "" {
		return "(empty first line)"
	}
	return line
}

// reachableTips collects unique starting commits for history walks.
func reachableTips(repo *git.Repository, includeTags bool) ([]*object.Commit, error) {
	dedup := make(map[plumbing.Hash]*object.Commit)
	refIter, err := repo.References()
	if err != nil {
		return nil, err
	}
	defer refIter.Close()
	err = refIter.ForEach(func(r *plumbing.Reference) error {
		name := r.Name()
		if strings.HasPrefix(name.String(), "refs/remotes/") {
			return nil
		}
		if name == plumbing.HEAD {
			if r.Type() == plumbing.HashReference {
				c, err := object.GetCommit(repo.Storer, r.Hash())
				if err == nil {
					dedup[c.Hash] = c
				}
			}
			return nil
		}
		if r.Type() == plumbing.SymbolicReference {
			return nil
		}
		if !name.IsBranch() {
			if !includeTags || !name.IsTag() {
				return nil
			}
		}
		h := r.Hash()
		if name.IsTag() {
			tag, err := object.GetTag(repo.Storer, h)
			if err == nil && tag.TargetType == plumbing.CommitObject {
				h = tag.Target
			} else if err == nil {
				return nil
			}
		}
		c, err := object.GetCommit(repo.Storer, h)
		if err != nil {
			return nil
		}
		dedup[c.Hash] = c
		return nil
	})
	if err != nil {
		return nil, err
	}
	if len(dedup) == 0 {
		return nil, fmt.Errorf("no refs pointing to commits found (empty repo or missing HEAD?)")
	}
	out := make([]*object.Commit, 0, len(dedup))
	for _, c := range dedup {
		out = append(out, c)
	}
	return out, nil
}

func scanTree(repo *git.Repository, prep *redact.Prepared, commit plumbing.Hash, treeHash plumbing.Hash, prefix string, rep *Report) error {
	t, err := object.GetTree(repo.Storer, treeHash)
	if err != nil {
		return err
	}
	for _, e := range t.Entries {
		full := path.Join(prefix, e.Name)
		switch e.Mode {
		case filemode.Dir:
			if err := scanTree(repo, prep, commit, e.Hash, full, rep); err != nil {
				return err
			}
		case filemode.Submodule:
			rep.Hits = append(rep.Hits, Hit{
				Commit: commit, Path: full, Kind: "submodule_skipped",
				Detail: "gitlink entry left unchanged (not traversed)",
			})
		default:
			blob, err := object.GetBlob(repo.Storer, e.Hash)
			if err != nil {
				return err
			}
			r, err := blob.Reader()
			if err != nil {
				return err
			}
			data, err := io.ReadAll(r)
			_ = r.Close()
			if err != nil {
				return err
			}
			if redact.LooksBinary(data) {
				rep.Hits = append(rep.Hits, Hit{
					Commit: commit, Path: full, Kind: "binary_skipped",
					Detail: "contains NUL in sniff window; not scanned",
				})
				continue
			}
			if _, ch := prep.Apply(data); ch {
				rep.Hits = append(rep.Hits, Hit{
					Commit: commit, Path: full, Kind: "text",
					Detail: previewChange(data, prep),
				})
			}
		}
	}
	return nil
}

func previewChange(data []byte, prep *redact.Prepared) string {
	newData, _ := prep.Apply(data)
	// Show first line that differs
	oldLines := bytes.Split(data, []byte("\n"))
	newLines := bytes.Split(newData, []byte("\n"))
	for i := 0; i < len(oldLines) && i < len(newLines); i++ {
		if !bytes.Equal(oldLines[i], newLines[i]) {
			s := string(oldLines[i])
			if len(s) > 120 {
				s = s[:120] + "…"
			}
			return fmt.Sprintf("line %d before: %q", i+1, s)
		}
	}
	return "content modified"
}

// Apply performs an in-place history rewrite: new objects are written to the
// same repository and refs are updated. Author and Committer metadata are
// preserved; PGP signatures and mergetag headers are dropped on rewritten commits.
func Apply(repo *git.Repository, opts Options) (*Report, error) {
	commitsMap, err := collectCommitGraph(repo, opts.IncludeTags)
	if err != nil {
		return nil, err
	}
	order, err := topoSort(commitsMap)
	if err != nil {
		return nil, err
	}

	eng := &engine{
		repo:         repo,
		storer:       repo.Storer,
		prep:         opts.Prepared,
		scanMessages: opts.ScanMessages,
		annotate:     opts.Annotate,
		blobCache:    map[plumbing.Hash]plumbing.Hash{},
		treeCache:    map[plumbing.Hash]plumbing.Hash{},
		commitMap:    map[plumbing.Hash]plumbing.Hash{},
		report:       &Report{},
	}

	for _, c := range order {
		if err := eng.rewriteCommit(c); err != nil {
			return nil, err
		}
	}

	if err := eng.updateRefs(opts.IncludeTags); err != nil {
		return nil, err
	}
	return eng.report, nil
}

func collectCommitGraph(repo *git.Repository, includeTags bool) (map[plumbing.Hash]*object.Commit, error) {
	tips, err := reachableTips(repo, includeTags)
	if err != nil {
		return nil, err
	}
	all := make(map[plumbing.Hash]*object.Commit)
	seen := map[plumbing.Hash]bool{}
	for _, tip := range tips {
		iter := object.NewCommitPreorderIter(tip, seen, nil)
		if err := iter.ForEach(func(c *object.Commit) error {
			all[c.Hash] = c
			return nil
		}); err != nil {
			return nil, err
		}
	}
	return all, nil
}

func topoSort(commits map[plumbing.Hash]*object.Commit) ([]*object.Commit, error) {
	indeg := make(map[plumbing.Hash]int)
	children := make(map[plumbing.Hash][]plumbing.Hash)
	for h, c := range commits {
		n := 0
		for _, p := range c.ParentHashes {
			if commits[p] != nil {
				n++
				children[p] = append(children[p], h)
			}
		}
		indeg[h] = n
	}
	var q []plumbing.Hash
	for h := range commits {
		if indeg[h] == 0 {
			q = append(q, h)
		}
	}
	var out []*object.Commit
	for len(q) > 0 {
		h := q[0]
		q = q[1:]
		out = append(out, commits[h])
		for _, ch := range children[h] {
			indeg[ch]--
			if indeg[ch] == 0 {
				q = append(q, ch)
			}
		}
	}
	if len(out) != len(commits) {
		return nil, fmt.Errorf("internal error: topo sort did not cover all commits (cycle?)")
	}
	return out, nil
}

type engine struct {
	repo         *git.Repository
	storer       storer.EncodedObjectStorer
	prep         *redact.Prepared
	scanMessages bool
	annotate     string
	blobCache    map[plumbing.Hash]plumbing.Hash
	treeCache    map[plumbing.Hash]plumbing.Hash
	commitMap    map[plumbing.Hash]plumbing.Hash
	report       *Report
}

func (e *engine) mapParent(h plumbing.Hash) plumbing.Hash {
	if nh, ok := e.commitMap[h]; ok {
		return nh
	}
	return h
}

func (e *engine) rewriteCommit(c *object.Commit) error {
	newParents := make([]plumbing.Hash, len(c.ParentHashes))
	for i, p := range c.ParentHashes {
		newParents[i] = e.mapParent(p)
	}

	newTree, treeHits, err := e.rewriteTree(c.Hash, c.TreeHash, "")
	if err != nil {
		return err
	}
	e.report.Hits = append(e.report.Hits, treeHits...)

	msg := c.Message
	msgRedacted := false
	if e.scanMessages {
		nb, ch := e.prep.Apply([]byte(msg))
		if ch {
			msg = string(nb)
			msgRedacted = true
		}
	}

	redacted := len(treeHits) > 0 || msgRedacted
	if e.annotate != "" && redacted && !strings.Contains(msg, e.annotate) {
		msg = strings.TrimRight(msg, "\n") + "\n\n" + e.annotate + "\n"
	}

	sameParents := slices.Equal(newParents, c.ParentHashes)
	if newTree == c.TreeHash && sameParents && msg == c.Message {
		e.commitMap[c.Hash] = c.Hash
		return nil
	}

	nc := &object.Commit{
		Author:       c.Author,
		Committer:    c.Committer,
		Message:      msg,
		TreeHash:     newTree,
		ParentHashes: newParents,
		Encoding:     c.Encoding,
	}
	if len(c.ExtraHeaders) > 0 {
		nc.ExtraHeaders = append([]object.ExtraHeader(nil), c.ExtraHeaders...)
	}

	obj := e.storer.NewEncodedObject()
	if err := nc.EncodeWithoutSignature(obj); err != nil {
		return err
	}
	newHash, err := e.storer.SetEncodedObject(obj)
	if err != nil {
		return err
	}
	e.commitMap[c.Hash] = newHash

	if redacted {
		e.report.Hits = append(e.report.Hits, Hit{
			Commit: c.Hash,
			Path:   "(summary)",
			Kind:   "text",
			Detail: fmt.Sprintf("new commit %s (was %s)", newHash.String()[:7], c.Hash.String()[:7]),
		})
	}
	return nil
}

func (e *engine) rewriteTree(commit plumbing.Hash, treeHash plumbing.Hash, prefix string) (plumbing.Hash, []Hit, error) {
	if nh, ok := e.treeCache[treeHash]; ok {
		return nh, nil, nil
	}
	t, err := object.GetTree(e.storer, treeHash)
	if err != nil {
		return plumbing.ZeroHash, nil, err
	}
	var hits []Hit
	entries := make([]object.TreeEntry, len(t.Entries))
	copy(entries, t.Entries)
	changed := false

	for i, entry := range t.Entries {
		full := path.Join(prefix, entry.Name)
		switch entry.Mode {
		case filemode.Dir:
			sub, subHits, err := e.rewriteTree(commit, entry.Hash, full)
			if err != nil {
				return plumbing.ZeroHash, nil, err
			}
			hits = append(hits, subHits...)
			if sub != entry.Hash {
				entries[i].Hash = sub
				changed = true
			}
		case filemode.Submodule:
			// unchanged
		default:
			nh, hh, err := e.rewriteBlob(commit, entry.Hash, full)
			if err != nil {
				return plumbing.ZeroHash, nil, err
			}
			hits = append(hits, hh...)
			if nh != entry.Hash {
				entries[i].Hash = nh
				changed = true
			}
		}
	}

	if !changed {
		e.treeCache[treeHash] = treeHash
		return treeHash, hits, nil
	}

	nt := &object.Tree{Entries: entries}
	sortTreeEntries(nt)
	obj := e.storer.NewEncodedObject()
	if err := nt.Encode(obj); err != nil {
		return plumbing.ZeroHash, nil, err
	}
	newHash, err := e.storer.SetEncodedObject(obj)
	if err != nil {
		return plumbing.ZeroHash, nil, err
	}
	e.treeCache[treeHash] = newHash
	return newHash, hits, nil
}

func sortTreeEntries(t *object.Tree) {
	slices.SortFunc(t.Entries, func(a, b object.TreeEntry) int {
		na := a.Name
		nb := b.Name
		if a.Mode == filemode.Dir {
			na += "/"
		}
		if b.Mode == filemode.Dir {
			nb += "/"
		}
		return strings.Compare(na, nb)
	})
}

func (e *engine) rewriteBlob(commit, blobHash plumbing.Hash, fullPath string) (plumbing.Hash, []Hit, error) {
	if nh, ok := e.blobCache[blobHash]; ok {
		return nh, nil, nil
	}
	blob, err := object.GetBlob(e.storer, blobHash)
	if err != nil {
		return plumbing.ZeroHash, nil, err
	}
	r, err := blob.Reader()
	if err != nil {
		return plumbing.ZeroHash, nil, err
	}
	data, err := io.ReadAll(r)
	_ = r.Close()
	if err != nil {
		return plumbing.ZeroHash, nil, err
	}
	if redact.LooksBinary(data) {
		e.blobCache[blobHash] = blobHash
		return blobHash, nil, nil
	}
	newData, changed := e.prep.Apply(data)
	if !changed {
		e.blobCache[blobHash] = blobHash
		return blobHash, nil, nil
	}

	obj := e.storer.NewEncodedObject()
	obj.SetType(plumbing.BlobObject)
	w, err := obj.Writer()
	if err != nil {
		return plumbing.ZeroHash, nil, err
	}
	if _, err := w.Write(newData); err != nil {
		return plumbing.ZeroHash, nil, err
	}
	if err := w.Close(); err != nil {
		return plumbing.ZeroHash, nil, err
	}
	newHash, err := e.storer.SetEncodedObject(obj)
	if err != nil {
		return plumbing.ZeroHash, nil, err
	}
	e.blobCache[blobHash] = newHash
	return newHash, []Hit{{
		Commit: commit,
		Path:   fullPath,
		Kind:   "text",
		Detail: previewChange(data, e.prep),
	}}, nil
}

func (e *engine) updateRefs(includeTags bool) error {
	refIter, err := e.repo.References()
	if err != nil {
		return err
	}
	defer refIter.Close()
	return refIter.ForEach(func(r *plumbing.Reference) error {
		name := r.Name()
		if r.Type() == plumbing.SymbolicReference {
			return nil
		}
		if strings.HasPrefix(name.String(), "refs/remotes/") {
			return nil
		}
		if name == plumbing.HEAD {
			old := r.Hash()
			nh, ok := e.commitMap[old]
			if !ok || nh == old {
				return nil
			}
			return e.repo.Storer.SetReference(plumbing.NewHashReference(plumbing.HEAD, nh))
		}
		if name.IsBranch() {
			old := r.Hash()
			nh, ok := e.commitMap[old]
			if !ok || nh == old {
				return nil
			}
			return e.repo.Storer.SetReference(plumbing.NewHashReference(name, nh))
		}
		if includeTags && name.IsTag() {
			return e.updateTagRef(r)
		}
		return nil
	})
}

func (e *engine) updateTagRef(r *plumbing.Reference) error {
	h := r.Hash()
	if t, err := object.GetTag(e.storer, h); err == nil {
		if t.TargetType != plumbing.CommitObject {
			return nil
		}
		newTarget, ok := e.commitMap[t.Target]
		if !ok || newTarget == t.Target {
			return nil
		}
		msg := strings.TrimSuffix(t.Message, "\n") + "\n"
		nt := &object.Tag{
			Name:       t.Name,
			Tagger:     t.Tagger,
			Message:    msg,
			TargetType: t.TargetType,
			Target:     newTarget,
		}
		obj := e.storer.NewEncodedObject()
		if err := nt.EncodeWithoutSignature(obj); err != nil {
			return err
		}
		newTagHash, err := e.storer.SetEncodedObject(obj)
		if err != nil {
			return err
		}
		return e.repo.Storer.SetReference(plumbing.NewHashReference(r.Name(), newTagHash))
	}
	// lightweight
	newH, ok := e.commitMap[h]
	if !ok || newH == h {
		return nil
	}
	return e.repo.Storer.SetReference(plumbing.NewHashReference(r.Name(), newH))
}
