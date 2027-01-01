package codewords

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/modelcall"
)

func project(t *testing.T, files map[string]string, known ...string) List {
	t.Helper()
	root := t.TempDir()
	for name, text := range files {
		p := filepath.Join(root, filepath.FromSlash(name))
		require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
		require.NoError(t, os.WriteFile(p, []byte(text), 0o600))
	}
	return Gather(root, known)
}

func (l List) name(n string) bool  { return slices.Contains(l.Names, modelcall.Fold(n)) }
func (l List) value(v string) bool { return slices.Contains(l.Values, v) }

func TestTheNamesOfTheCodeAreGathered(t *testing.T) {
	t.Parallel()
	got := project(t, map[string]string{
		"src/api.ts":     "await post(`https://api.crm.example/v1/warehouses/${id}/pallets?dock_side=1`, { palletWeight, 'forklift_id': f }); form.append(\"crate-lid\", x); h['Cargo-Ref'] = 1; go({ type: 'ware.moved' })",
		"src/page.tsx":   "export const Shelf = ({ gaugeLevel }) => <p className={tone}>Meet {gaugeLevel} Doe</p>",
		"src/box.vue":    "<template><p :holder=\"boxOwner\" tint=\"x\">Meet {{ boxLabel }} Doe</p></template><script>const lidWidth = 1</script>",
		"app/order.py":   "def restock(self):\n    return {\"shelf_level\": self.gauge}  # done\n",
		"app/view.erb":   "<p>Meet <%= cart.wheel_count %> Doe</p>",
		"app/page.php":   "<p>Meet</p><?php echo $trolley->axle; ?>",
		"main.go":        "type Crate struct { Lid string `json:\"lid_colour\"` }",
		"db/schema.sql":  "CREATE TABLE tarpaulins (eyelets int); INSERT INTO tarpaulins (eyelets) VALUES (1);",
		"config/app.yml": "winch:\n  rope_length: 3\n",
		"app/q.graphql":  "query Hoist { crane { hookLoad } }",
	})
	for _, n := range strings.Fields("warehouses pallets dock_side palletWeight forklift_id crate_lid cargo_ref gaugeLevel tone holder tint boxOwner boxLabel lidWidth restock shelf_level gauge wheel_count trolley axle Crate lid_colour tarpaulins eyelets winch rope_length Hoist crane hookLoad metadata") {
		require.True(t, got.name(n), n)
	}
	require.True(t, got.value("ware.moved"))
	require.False(t, got.name("pallet"), "a piece of a name is no name")
	require.False(t, got.name("weight"))
	require.Empty(t, got.Skipped)
}

// People are named in comments, in sentences, on pages, and in made up data. None of
// that is a name of the code. Each file has one place where a person stands.
func TestPeopleInAProjectAreOnNoList(t *testing.T) {
	t.Parallel()
	for file, text := range map[string]string{
		"src/a.ts":            "// NOTE(jane): ask smith\nconst seen = 1",
		"src/b.ts":            "/* jane smith wrote this */ const seen = 1",
		"src/c.ts":            "const seen = \"Dear jane smith\"; send('jane@smith.test')",
		"src/d.py":            "# by jane smith\n\"\"\"jane and smith said so\"\"\"\nseen = 'hello jane, smith'\n",
		"src/e.jsx":           "const seen = () => <p>Meet Jane Smith</p>",
		"src/f.tsx":           "const seen = () => <p>Meet {x} Jane Smith (CEO) <b>Jane</b> {y} Smith</p>",
		"src/g.vue":           "<template><p title=\"Jane Smith\">Meet Jane Smith {{ seen }}</p></template>",
		"src/h.svelte":        "<script>let seen = 1</script><p>Jane Smith</p>",
		"src/i.php":           "<h1>Jane Smith</h1><?php $seen = 1; ?><p>Jane</p>",
		"src/j.erb":           "<p>Jane Smith</p><% seen = 1 %>",
		"src/k.rb":            "seen = <<~TEXT\n  Meet Jane Smith\nTEXT\nall = %w[jane smith]\n",
		"config/l.yml":        "seen: jane\nother: [jane, smith]\nlist:\n  - jane\n  - Smith\n",
		"config/m.toml":       "seen = \"jane\"\n[smithy]\nx = 'smith'\n",
		"db/n.sql":            "-- jane\nINSERT INTO seen VALUES ('jane','smith'), ('Jane Smith');",
		"db/o.sql":            "CREATE TABLE seen (id int);\nCOPY seen (id) FROM stdin;\njane\tsmith\n\\.\n",
		"db/p.sql":            "CREATE TABLE seen (id int); SELECT $$jane smith$$, $x$jane$x$;",
		"src/user.test.ts":    "const seen = 1, jane = 1, smith = 1",
		"tests/q.py":          "jane = smith = 1",
		"src/UserTest.java":   "int jane, smith;",
		"fixtures/r.ts":       "const jane = 1, smith = 2",
		"db/seeds.rb":         "jane = smith = 1",
		"node_modules/x/i.js": "const jane = 1, smith = 2",
		"people.json":         `{"jane": 1, "smith": "jane"}`,
		"README.md":           "jane smith",
		"run.sh":              "echo jane smith",
	} {
		got := project(t, map[string]string{file: text, "src/z.ts": "const seen = 1"})
		require.True(t, got.name("seen"))
		for _, n := range []string{"jane", "smith", "Jane", "Smith", "jane_smith"} {
			require.False(t, got.name(n), "%s is a name in %s", n, file)
			require.False(t, got.value(n), "%s is a value in %s", n, file)
		}
	}
	got := project(t, map[string]string{"src/a.ts": "const all = [\n  \"Ottoline\",\n  \"Zebedee\", 'America/St_Quentin'\n]\nsend({ \"Recipient\": x }, [\"warehouse\"])"})
	for _, w := range []string{"Ottoline", "Zebedee", "St_Quentin", "America"} {
		require.False(t, got.name(w), w)
		require.False(t, got.value(w), w)
	}
	require.True(t, got.name("recipient"))
	require.True(t, got.value("warehouse"))
}

// jane_doe stands in a test, or jane in one file and doe in another. Neither is the
// name jane_doe of the code. A variable smith is not the value Smith.
func TestTheThreeCasesOfTheReview(t *testing.T) {
	t.Parallel()
	for _, files := range []map[string]string{
		{"a.ts": "const jane = 1", "b.ts": "const doe = 2", "z.ts": "const type = 1"},
		{"a.test.ts": "const jane_doe = 1", "z.ts": "const type = 1"},
	} {
		list := project(t, files)
		require.False(t, list.name("jane_doe"))
	}
	require.False(t, project(t, map[string]string{"a.ts": "const smith = 1"}).value("Smith"))
	require.False(t, project(t, map[string]string{"a.ts": "const smith = 1"}).value("smith"))
}

// A password can be a word that the code uses, and so can the name of somebody the
// environment signs in.
func TestWhatTheEngineKnowsToBePrivateIsOnNoList(t *testing.T) {
	t.Parallel()
	files := map[string]string{"a.ts": "const tulip = 1, seen = 2, x = 'Tulip'; go('tulip', 'other', 'abc'); let abc = 1; const TuLip = 1"}
	require.True(t, project(t, files).name("tulip"), "the control")
	require.True(t, project(t, files).value("Tulip"), "the control")
	got := project(t, files, "TULIP", "abc")
	for _, w := range []string{"tulip", "Tulip", "abc"} {
		require.False(t, got.name(w), w)
		require.False(t, got.value(w), w)
	}
	require.True(t, got.name("seen"))
	require.True(t, got.value("other"))
}

// A table that somebody generated can hold ten thousand surnames.
func TestAFileThatIsATableIsSkippedAndNamed(t *testing.T) {
	t.Parallel()
	var many, values, few strings.Builder
	for i := range 1100 {
		id := "q" + strings.Map(func(r rune) rune { return 'a' + r - '0' }, fmt.Sprintf("%05d", i))
		fmt.Fprintf(&many, "const %s = 1\n", id)
		fmt.Fprintf(&values, "add('%s');\n", id)
		if i < 900 {
			fmt.Fprintf(&few, "const k%s = 1\n", id)
		}
	}
	got := project(t, map[string]string{"src/names.ts": many.String(), "src/values.ts": values.String(), "src/large.ts": few.String(),
		"src/api.ts": "// Code generated by x. DO NOT EDIT.\nconst marmaduke = 1"})
	require.ElementsMatch(t, []string{"src/names.ts", "src/values.ts", "src/api.ts"}, got.Skipped)
	require.False(t, got.name("qaaaaa"))
	require.False(t, got.value("qaaaaa"))
	require.False(t, got.name("marmaduke"))
	require.True(t, got.name("kqaaaaa"), "the control: a large file that somebody wrote is read")
}

func TestTheListsStaySmall(t *testing.T) {
	t.Parallel()
	count := map[string]int{"often": 50}
	for i := range 30000 {
		count[fmt.Sprintf("n%d", i)] = 1
	}
	all := most(count, maxNames)
	require.Len(t, all, maxNames)
	require.Contains(t, all, "often", "what is used most stays")
}

func TestAFileOfBegunHeredocsIsSkippedAndNotSearched(t *testing.T) {
	t.Parallel()
	began := time.Now()
	got := project(t, map[string]string{"a.rb": strings.Repeat("x <<name\n", 60000), "b.rb": "x = <<A\n jane\nA\nseen = 1"})
	require.Equal(t, []string{"a.rb"}, got.Skipped)
	require.True(t, got.name("seen"))
	require.Less(t, time.Since(began), 20*time.Second)
}
