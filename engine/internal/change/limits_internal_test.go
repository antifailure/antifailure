package change

import (
	"bytes"
	"context"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func patch(name string, lines ...string) string {
	return "diff --git a/" + name + " b/" + name + "\n--- a/" + name + "\n+++ b/" + name + "\n@@ -0,0 +1," +
		"9 @@\n+" + strings.Join(lines, "\n+") + "\n"
}

func TestAFileTooLargeIsNamedAndHidesNothingBehindIt(t *testing.T) {
	long := strings.Repeat("x", 40)
	for name, tc := range map[string]struct {
		diff           string
		perFile, inAll int
		unread         []string
	}{
		"small":                    {patch("a.txt", "1") + patch("b.py", "2"), 100, 1000, nil},
		"many lines in one file":   {patch("a.py", long, long, long) + patch("b.py", "2"), 100, 1000, []string{"a.py"}},
		"one long line":            {patch("a.py", long+long+long) + patch("b.py", "2"), 100, 1000, []string{"a.py"}},
		"all files together":       {patch("a.txt", long) + patch("b.py", long) + patch("c.py", long), 100, 90, []string{"c.py"}},
		"a picture that is large":  {patch("logo.png", long+long+long, "\x00") + patch("b.py", "2"), 100, 1000, nil},
		"the last one":             {patch("a.py", "1") + patch("b.sh", long, long, long), 100, 1000, []string{"b.sh"}},
		"a long line that is gone": {strings.ReplaceAll(patch("a.txt", long+long+long), "\n+"+long, "\n-"+long) + patch("b.py", "2"), 100, 1000, nil},
	} {
		t.Run(name, func(t *testing.T) {
			files, truncated, err := parseDiff(strings.NewReader(tc.diff), tc.perFile, tc.inAll, nil)
			require.NoError(t, err)
			require.Len(t, files, strings.Count(tc.diff, "diff --git"), "every name is there")
			assignReaders(files, nil)
			var unread []string
			for _, f := range files {
				if f.Hides {
					unread = append(unread, f.Path)
					require.True(t, f.LinesTruncated)
				}
			}
			require.Equal(t, tc.unread, unread)
			require.Equal(t, len(tc.unread) > 0, truncated)
		})
	}
}

// A table of figures that nobody reads takes no room from the code behind it, and
// code takes room from code as before.
func TestAFileNobodyReadsTakesNoRoomFromCode(t *testing.T) {
	long := strings.Repeat("x", 40)
	diff := patch("a.csv", long) + patch("b.csv", long) + patch("c.csv", long) + patch("d.py", long) + patch("e.py", long) + patch("f.py", long)
	files, truncated, err := parseDiff(strings.NewReader(diff), 100, 90, func(_ int, f *File) bool { return strings.HasSuffix(f.Path, ".py") })
	require.NoError(t, err)
	require.True(t, truncated)
	assignReaders(files, nil)
	var large, held []string
	for _, f := range files {
		if f.TooLarge {
			large = append(large, f.Path)
		}
		if f.Hides {
			held = append(held, f.Path)
		}
	}
	require.Equal(t, []string{"c.csv", "f.py"}, large)
	require.Equal(t, []string{"f.py"}, held)
}

// Without contents there is no line that says the name by itself, and the header
// alone was cut at the first " b/" in it.
func TestTheNameOfAFileThatOnlyChangedItsModeIsReadWhole(t *testing.T) {
	files, _, err := ParseUnifiedDiff(strings.NewReader("diff --git a/x b/y.py b/x b/y.py\nold mode 100644\nnew mode 100755\n"))
	require.NoError(t, err)
	require.Len(t, files, 1)
	require.Equal(t, "x b/y.py", files[0].Path)
}

// The rules that look for hosts and the like stop there. Who reads the file
// itself does not.
func TestTheContentRulesReadTheBeginningOnly(t *testing.T) {
	files, truncated, err := ParseUnifiedDiff(strings.NewReader(patch("a.py", strings.Split(strings.TrimSuffix(strings.Repeat("x = 1\n", MaxAddedLines+500), "\n"), "\n")...)))
	require.NoError(t, err)
	require.False(t, truncated)
	require.Len(t, files[0].AddedLines, MaxAddedLines+500)
	require.Len(t, files[0].forRules(), MaxAddedLines)
	require.Contains(t, strings.Join(Analyze(Options{Files: files}).Blind, " "), "only the first 4000")
}

func TestAnUnreadFileSelectsEveryCheckAndAPictureDoesNot(t *testing.T) {
	for name, all := range map[string]bool{"requirements.txt": true, "logo.png": false} {
		files := []File{{Path: name, Status: StatusModified, Kind: KindFile, Binary: true}}
		assignReaders(files, nil)
		require.Equal(t, all, Analyze(Options{Files: files}).Truncated, name)
	}
}

// An empty line is one byte in the file and many times that in memory, so lines
// are counted as well.
func TestAFileOfEmptyLinesIsTooLarge(t *testing.T) {
	added := func(name string, n int) string {
		return "diff --git a/" + name + " b/" + name + "\nnew file mode 100644\n--- /dev/null\n+++ b/" + name + "\n@@ -0,0 +1," + strconv.Itoa(n) + " @@\n" +
			strings.Repeat("+\n", n)
	}
	files, _, err := ParseUnifiedDiff(strings.NewReader(added("a.py", MaxFileLines) + added("b.py", MaxFileLines+1)))
	require.NoError(t, err)
	require.False(t, files[0].TooLarge)
	require.Len(t, files[0].AddedLines, MaxFileLines)
	require.True(t, files[1].TooLarge)
	require.Len(t, files[1].AddedLines, MaxFileLines)

	var all strings.Builder
	for i := range MaxDiffLines / MaxFileLines {
		all.WriteString(added(strconv.Itoa(i)+".py", MaxFileLines))
	}
	files, _, err = ParseUnifiedDiff(strings.NewReader(all.String() + added("last.py", 1)))
	require.NoError(t, err)
	require.False(t, files[len(files)-2].TooLarge)
	require.True(t, files[len(files)-1].TooLarge, "and so they are in all files together")

	wide := append([]byte{0xff, 0xfe}, bytes.Repeat([]byte("\n\x00"), MaxFileLines-1)...)
	_, ok := textOf("a.ps1", wide)
	require.True(t, ok)
	_, ok = textOf("a.ps1", append(wide, '\n', 0))
	require.False(t, ok, "the text of Windows")

	r := newRepo(t)
	r.commit(map[string]string{"a.py": strings.Repeat("\n", MaxFileLines), "b.py": strings.Repeat("\n", MaxFileLines+1)})
	var moved []File
	for _, name := range []string{"a.py", "b.py"} {
		moved = append(moved, File{Path: name, OldPath: name + ".md", Status: StatusRenamed, Kind: KindFile, blob: r.git("rev-parse", "HEAD:"+name)})
	}
	readMovedIn(context.Background(), r.dir, moved, nil, MaxFileBytes, MaxDiffBytes)
	require.False(t, moved[0].TooLarge)
	require.True(t, moved[1].TooLarge, "one that comes to the review by its new name")
}
