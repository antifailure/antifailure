package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestAPrivateWordIsFound(t *testing.T) {
	for _, s := range []string{
		"The report lists rows rather than tables.\n",
		"The report lists rows rather\nthan tables.\n",
		"Every environment is a branch of a golden.\n",
		"A signed attestation is written.\n",
		"The sidecar answers.\n",
		"Each resource is journaled.\n",
		"The network is sealed.\n",
		"Migrations are rehearsed first.\n",
		"It copies a referential subset.\n",
		"The network is fail-closed.\n",
		"This order is load bearing.\n",
	} {
		if got := CheckPlain("x.md", s); len(got) != 1 {
			t.Errorf("%q: want one finding, got %d", s, len(got))
		}
	}
}

func TestACommandKeepsItsName(t *testing.T) {
	for name, s := range map[string]string{
		"x.md":   "Run `af golden refresh` first.\n\n```sh\n# the golden, rather than a copy\naf golden list\n```\n",
		"x.jsx":  "// a sidecar, rather than a proxy\n/* the golden\n is attested */\nconst key = 'golden';\n",
		"y.md":   "The masked copy is ready. See the [journal](/docs/concepts/journal).\n",
		"url.ts": "const a = 'https://antifailure.dev/docs';\n",
	} {
		if got := CheckPlain(name, s); len(got) != 0 {
			t.Errorf("%s should be clean, got %+v", name, got)
		}
	}
}

func TestVisibleTextInTheSiteIsRead(t *testing.T) {
	got := CheckPlain("x.jsx", "/* one\n two */\nconst a = 'The sidecar answers.';\n")
	if len(got) != 1 || got[0].num != 3 {
		t.Fatalf("want one finding on line 3, got %+v", got)
	}
}

func TestAListedPageThatIsMissingFails(t *testing.T) {
	if _, _, err := checkPlainPages(t.TempDir()); err == nil {
		t.Fatal("no page on the list exists here, so nothing was checked and that must fail")
	}
}

func TestAListedFolderWithNoPagesFails(t *testing.T) {
	root := t.TempDir()
	for _, page := range plainPages {
		at := filepath.Join(root, filepath.FromSlash(page))
		if plainExts[filepath.Ext(page)] {
			if err := os.MkdirAll(filepath.Dir(at), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(at, []byte("Fine.\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			continue
		}
		if err := os.MkdirAll(at, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := checkPlainPages(root); err == nil {
		t.Fatal("an empty folder on the list must fail")
	}
}

func TestTheRealPagesArePlain(t *testing.T) {
	n, found, err := checkPlainPages(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	if n < len(plainPages) {
		t.Fatalf("read %d files for %d listed pages", n, len(plainPages))
	}
	for _, f := range found {
		t.Errorf("%s:%d %s", f.file, f.num, f.what)
	}
}
