package change

import (
	"bufio"
	"bytes"
	"context"
	"io"
	"path"
	"slices"
	"strings"

	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// maxLink is longer than any path a system would follow.
const maxLink = 4096

// settleLinks lets a link be when each check that would read it reads the file it
// leads to. assignReaders comes first and has named every link.
//
// The file has to be in the repository at the same commit. When the change
// touches it, it must have been read. When it does not, it must be one that those
// checks read whenever it changes: a script that lay in a text file was read by
// nobody, and the link is what makes it run. Nor may it be a test that the
// application runs from now on. The same goes for a link that no check
// would read and whose name does not say what it is. Either way its contents have to be
// text under the name of the link too, because that name says what runs them.
//
// Only a link that is new under its name. One in the place of a file takes away
// what the file did, and one that led elsewhere before takes away what that did.
// Reading where it leads now shows neither.
func settleLinks(ctx context.Context, dir, head string, files []File, rules *schema.Change) {
	links := map[string][]int{}
	var blobs []string
	for i, f := range files {
		if f.Kind != KindLink || !f.Hides || f.link == "" || f.Status == StatusModified {
			continue
		}
		if links[f.link] == nil {
			blobs = append(blobs, f.link)
		}
		links[f.link] = append(links[f.link], i)
	}
	leadsTo := map[int]string{}
	var names []string
	catFile(ctx, dir, "--batch", blobs, func(blob string, n int, in *bufio.Reader) error {
		if n > maxLink {
			_, err := in.Discard(n)
			return err
		}
		text := make([]byte, n)
		if _, err := io.ReadFull(in, text); err != nil {
			return err
		}
		for _, i := range links[blob] {
			if p, ok := follow(files[i].Path, string(text)); ok {
				leadsTo[i] = p
				names = append(names, p)
			}
		}
		return nil
	})
	if len(names) == 0 {
		return
	}
	slices.Sort(names)
	there := filesAt(ctx, dir, head, slices.Compact(names))
	contents := contentsOf(ctx, dir, there)
	for i, p := range leadsTo {
		f := &files[i]
		at := slices.IndexFunc(there, func(t File) bool { return t.Path == p })
		if at < 0 || there[at].Kind != KindFile {
			continue
		}
		if raw, ok := contents[there[at].blob]; !ok || !isText(f.Path, raw) || !isText(p, raw) {
			continue
		}
		var target *File
		readers := readersOf(p, there[at].Script, rules)
		if c := slices.IndexFunc(files, func(c File) bool { return c.Path == p }); c >= 0 {
			if files[c].NotRead != "" {
				continue
			}
			readers, target = files[c].For, &files[c]
		}
		// One that no check would read by its name can be started as a program, so what it
		// leads to has to be read as one. A list of packages is read as a list.
		if len(f.For) == 0 && !slices.Contains(readers, CodeReview) {
			continue
		}
		if slices.ContainsFunc(f.For, func(r Reader) bool { return !slices.Contains(readers, r) }) {
			continue
		}
		// The review may have run out of room for one that waits or that is accepted at its
		// path. Through the link that no longer counts, and nobody is going to read it when
		// this change leaves it alone.
		if target == nil && (len(f.For) == 0 || slices.Contains(f.For, CodeReview)) &&
			mayGoUnread(p, rules) && !mayGoUnread(f.Path, rules) {
			continue
		}
		f.NotRead, f.Hides, f.LinksTo = "it is a link to "+p+", which is read by itself", false, p
		// It was accepted at its own path. A link among the tests is another one too, and
		// whoever accepted the path did not look at where a link brings it.
		if target != nil && !accepts(rules, f.Path) {
			target.MayLack = false
		}
		// The application may run it through the link, so it no longer waits.
		if target != nil && !f.MayWait {
			target.Aside, target.MayWait = false, false
		}
	}
}

// contentsOf are the contents of files, without those too large to be read.
func contentsOf(ctx context.Context, dir string, files []File) map[string][]byte {
	out, inAll := map[string][]byte{}, MaxDiffBytes
	var blobs []string
	for _, f := range files {
		if !slices.Contains(blobs, f.blob) {
			blobs = append(blobs, f.blob)
		}
	}
	catFile(ctx, dir, "--batch", blobs, func(blob string, n int, in *bufio.Reader) error {
		if n > MaxFileBytes || n > inAll {
			_, err := in.Discard(n)
			return err
		}
		inAll -= n
		raw := make([]byte, n)
		if _, err := io.ReadFull(in, raw); err != nil {
			return err
		}
		out[blob] = raw
		return nil
	})
	return out
}

// isText reports what the review would be shown as text in a file of this name.
func isText(p string, raw []byte) bool {
	_, wide := TextOf(p, raw)
	return wide || bytes.IndexByte(raw, 0) < 0
}

// follow is the file in the repository that a link leads to, by the names alone.
// Going up is only taken at the start. After the name of a folder it would depend
// on whether that folder is a link itself.
func follow(link, target string) (string, bool) {
	if target == "" || strings.HasPrefix(target, "/") || strings.HasSuffix(target, "/") || strings.ContainsAny(target, "\\\x00") {
		return "", false
	}
	down := false
	for _, part := range strings.Split(target, "/") {
		switch part {
		case "", ".":
		case "..":
			if down {
				return "", false
			}
		default:
			down = true
		}
	}
	p := path.Join(path.Dir(link), target)
	return p, down && p != ".." && !strings.HasPrefix(p, "../")
}

// filesAt are the files of these names at a commit, with what they are. A name
// that is a folder, a link, or lies behind a link is not among them.
func filesAt(ctx context.Context, dir, commit string, names []string) []File {
	var out []File
	for part := range slices.Chunk(names, 200) {
		listed, err := gitOut(ctx, dir, append([]string{"ls-tree", "--full-tree", "-z", ResolveCommit(ctx, dir, commit), "--"}, part...)...)
		if err != nil {
			return nil
		}
		for _, line := range strings.Split(listed, "\x00") {
			// <mode> <type> <blob>, a tab, and the name.
			about, name, _ := strings.Cut(line, "\t")
			if f := strings.Fields(about); len(f) == 3 && kindOf(f[0]) == KindFile {
				out = append(out, File{Path: name, Status: StatusModified, blob: f[2]})
			}
		}
	}
	askKinds(ctx, dir, out)
	return out
}
