package change

import (
	"context"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// Removed lines are kept for a file that a check reads, and only so many. They
// take no room from the added ones.
func TestParseDiffKeepsWhatIsTakenAway(t *testing.T) {
	const diff = `diff --git a/a.js b/a.js
--- a/a.js
+++ b/a.js
@@ -3,2 +2,0 @@ f()
-guard()
-more()
@@ -9 +7 @@ f()
-old()
+new()
diff --git a/b.txt b/b.txt
--- a/b.txt
+++ b/b.txt
@@ -1,2 +1 @@
-one
 two
diff --git a/c.js b/c.js
--- a/c.js
+++ b/c.js
@@ -1,2 +1 @@
-one
+two
`
	read := func(_ int, f *File) bool { return f.Path != "b.txt" }
	files, _, err := parseDiff(strings.NewReader(diff), 100, 1000, read)
	require.NoError(t, err)
	require.Len(t, files, 3)
	require.Equal(t, []RemovedLine{{3, "guard()"}, {3, "more()"}, {7, "old()"}}, files[0].RemovedLines)
	require.Equal(t, []AddedLine{{N: 7, Text: "new()"}}, files[0].AddedLines)
	require.Empty(t, files[1].RemovedLines, "nobody reads it")
	require.Equal(t, 1, files[1].Removed, "and it is counted all the same")
	require.Equal(t, []RemovedLine{{1, "one"}}, files[2].RemovedLines)
	for _, f := range files {
		require.False(t, f.RemovedCut)
	}

	files, _, err = parseDiff(strings.NewReader(diff), 16, 1000, read)
	require.NoError(t, err)
	require.True(t, files[0].RemovedCut, "one file has a limit")
	require.Len(t, files[0].RemovedLines, 2)
	require.Len(t, files[0].AddedLines, 1)
	require.False(t, files[2].RemovedCut)

	files, _, err = parseDiff(strings.NewReader(diff), 100, 22, read)
	require.NoError(t, err)
	require.False(t, files[0].RemovedCut)
	require.True(t, files[2].RemovedCut, "and all of them have one")
	require.Len(t, files[2].AddedLines, 1)

	files, _, err = parseDiff(strings.NewReader(strings.ReplaceAll(diff, "guard()", "gu\x00rd()")), 100, 1000, read)
	require.NoError(t, err)
	require.True(t, files[0].RemovedCut, "a line that is no text is not shown, and that is said")
	require.Empty(t, files[0].RemovedLines)
}

// What a file held is read in full when it goes to where nobody reads it. What
// cannot be read is named, and what was never code is no loss.
func TestReadTakenAwayReadsWhatWasThere(t *testing.T) {
	r := newRepo(t)
	r.commit(map[string]string{
		"a.js": "one\r\ntwo\n", "wide.ts": "\xff\xfeo\x00n\x00e\x00\n\x00", "bytes.js": "a\x00\n", "large.js": strings.Repeat("0123456789\n", 200),
		"tests/tool.js": "x\n", "read.js": "x\n",
	})
	file := func(was, now string) File {
		return File{Path: now, OldPath: was, Status: StatusRenamed, Kind: KindFile, oldBlob: r.git("rev-parse", "HEAD:"+was)}
	}
	files := []File{
		file("a.js", "a.md"), file("wide.ts", "wide.md"), file("bytes.js", "bytes.md"), file("large.js", "large.md"),
		file("tests/tool.js", "tests/tool.md"), file("read.js", "new.js"), file("a.js", "held.md"),
	}
	assignReaders(files, nil)
	files[6].Hides = true
	readTakenAway(context.Background(), r.dir, files, nil, 1000, 10000)
	lines := func(l ...string) (out []RemovedLine) {
		for _, s := range l {
			out = append(out, RemovedLine{1, s})
		}
		return out
	}
	want := map[string][]RemovedLine{"a.js": lines("one", "two"), "wide.ts": lines("one"), "bytes.js": nil, "large.js": nil, "tests/tool.js": lines("x")}
	seen := map[string]bool{}
	for _, f := range files[:5] {
		if f.gone == nil {
			continue
		}
		seen[f.gone.Path] = true
		require.Equal(t, want[f.gone.Path], f.gone.RemovedLines, f.gone.Path)
		require.Equal(t, want[f.gone.Path] == nil, f.gone.RemovedCut, f.gone.Path)
		require.Equal(t, f.gone.Path == "tests/tool.js", f.gone.Aside, f.gone.Path)
	}
	require.Len(t, seen, len(want))
	require.Nil(t, files[5].gone, "it is read under its new name")
	require.Nil(t, files[6].gone, "it is named as unread already")

	// There is room for the first and not for what comes after it.
	readTakenAway(context.Background(), r.dir, files[:2], nil, 1000, 10)
	require.False(t, files[0].gone.RemovedCut)
	require.True(t, files[1].gone.RemovedCut)
	// git has no such contents.
	files[0].oldBlob = strings.Repeat("1", 40)
	readTakenAway(context.Background(), r.dir, files[:1], nil, 1000, 1000)
	require.True(t, files[0].gone.RemovedCut)
}

// An empty line is one byte in the file and many times that in memory, so what is
// taken away has the limits on lines that what is added has.
func TestWhatIsTakenAwayHasLimitsOnLines(t *testing.T) {
	removed := func(name string, n int) string {
		return "diff --git a/" + name + " b/" + name + "\ndeleted file mode 100644\n--- a/" + name + "\n+++ /dev/null\n@@ -1," + strconv.Itoa(n) + " +0,0 @@\n" +
			strings.Repeat("-\n", n)
	}
	files, _, err := ParseUnifiedDiff(strings.NewReader(removed("a.py", MaxFileLines) + removed("b.py", MaxFileLines+1)))
	require.NoError(t, err)
	require.False(t, files[0].RemovedCut)
	require.True(t, files[1].RemovedCut)
	var all strings.Builder
	for i := range MaxDiffLines / MaxFileLines {
		all.WriteString(removed(strconv.Itoa(i)+".py", MaxFileLines))
	}
	files, _, err = ParseUnifiedDiff(strings.NewReader(all.String() + removed("last.py", 1)))
	require.NoError(t, err)
	require.False(t, files[len(files)-2].RemovedCut)
	require.True(t, files[len(files)-1].RemovedCut, "and so they are in all files together")

	r := newRepo(t)
	contents := map[string]string{"large.py": strings.Repeat("\n", MaxFileLines+1), "last.py": "\n"}
	names := []string{"large.py"}
	for i := range MaxDiffLines / MaxFileLines {
		name := strconv.Itoa(i) + ".py"
		names, contents[name] = append(names, name), strconv.Itoa(i)+strings.Repeat("\n", MaxFileLines)
	}
	names = append(names, "last.py")
	r.commit(contents)
	var moved []File
	for _, name := range names {
		moved = append(moved, File{Path: name + ".md", OldPath: name, Status: StatusRenamed, Kind: KindFile, oldBlob: r.git("rev-parse", "HEAD:"+name)})
	}
	assignReaders(moved, nil)
	readTakenAway(context.Background(), r.dir, moved, nil, MaxFileBytes, MaxDiffBytes)
	for i, f := range moved {
		require.Equal(t, i == 0 || i == len(moved)-1, f.gone.RemovedCut, "%d", i)
	}
}
