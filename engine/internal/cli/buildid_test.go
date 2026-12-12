package cli

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
)

const (
	olderBuildID = "20261211-090000-0a1b2c3"
	newerBuildID = "20261212-153045-1a2b3c4"
)

func TestParseBuild(t *testing.T) {
	for _, tc := range []struct {
		name, in, id string
		ok           bool
	}{
		{"tag", "build-" + newerBuildID, newerBuildID, true},
		{"bare id", newerBuildID, newerBuildID, true},
		{"legacy tag", "v1.10.0", "", false},
		{"legacy bare", "1.10.0", "", false},
		{"dev", "dev", "", false},
		{"empty", "", "", false},
		{"tag with no id", "build-", "", false},
		{"doubled prefix", "build-build-" + newerBuildID, "", false},
		{"short sha", "build-20261212-153045-1a2b3c", "", false},
		{"long sha", "build-20261212-153045-1a2b3c45", "", false},
		{"short date", "build-2026121-153045-1a2b3c4", "", false},
		{"short time", "build-20261212-15304-1a2b3c4", "", false},
		{"uppercase hex", "build-20261212-153045-1A2B3C4", "", false},
		{"non hex sha", "build-20261212-153045-1a2b3cz", "", false},
		{"trailing space", "build-" + newerBuildID + " ", "", false},
		{"leading space", " build-" + newerBuildID, "", false},
		{"trailing newline", "build-" + newerBuildID + "\n", "", false},
		{"missing separator", "build-202612121530451a2b3c4", "", false},
		{"garbage", "build-garbage", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			id, ok := parseBuild(tc.in)
			if ok != tc.ok || id != tc.id {
				t.Fatalf("parseBuild(%q) = (%q, %v), want (%q, %v)", tc.in, id, ok, tc.id, tc.ok)
			}
		})
	}
}

func TestBareVersion(t *testing.T) {
	for _, tc := range []struct{ tag, want string }{
		{"build-" + newerBuildID, newerBuildID},
		{newerBuildID, newerBuildID},
		{"v1.10.0", "1.10.0"},
		{"1.10.0", "1.10.0"},
	} {
		if got := bareVersion(tc.tag); got != tc.want {
			t.Fatalf("bareVersion(%q) = %q, want %q", tc.tag, got, tc.want)
		}
	}
}

// Every pair class: build against build, legacy against build, build against
// legacy, legacy against legacy, and the inputs that cannot be ordered at all.
func TestCompareVersions(t *testing.T) {
	for _, tc := range []struct {
		name, installed, latest string
		order                   int
		comparable              bool
	}{
		{"builds: installed older", "build-" + olderBuildID, "build-" + newerBuildID, -1, true},
		{"builds: installed newer", "build-" + newerBuildID, "build-" + olderBuildID, 1, true},
		{"builds: same", "build-" + newerBuildID, "build-" + newerBuildID, 0, true},
		{"builds: same second, sha breaks the tie", "build-20261212-153045-aaaaaaa", "build-20261212-153045-bbbbbbb", -1, true},
		{"builds: bare ids compare too", newerBuildID, olderBuildID, 1, true},
		{"builds: mixed bare and tag", "build-" + olderBuildID, newerBuildID, -1, true},
		{"legacy installed, build latest", "v1.10.0", "build-" + newerBuildID, -1, true},
		{"legacy installed, build latest, bare", "1.10.0", newerBuildID, -1, true},
		{"build installed, legacy latest", "build-" + newerBuildID, "v1.10.1", 1, true},
		{"legacy: installed older", "v1.10.0", "v1.10.1", -1, true},
		{"legacy: installed newer", "v1.10.1", "v1.10.0", 1, true},
		{"legacy: same", "v1.10.0", "v1.10.0", 0, true},
		{"legacy: same with and without v", "v1.10.0", "1.10.0", 0, true},
		{"legacy: numeric not textual", "v1.9.0", "v1.10.0", -1, true},
		{"dev installed", "dev", "build-" + newerBuildID, 0, false},
		{"dev installed, legacy latest", "dev", "v1.10.0", 0, false},
		{"malformed build installed", "build-garbage", "v1.10.0", 0, false},
		{"malformed build installed, build latest", "build-20261212-153045-1A2B3C4", "build-" + newerBuildID, 0, false},
		{"empty installed", "", "build-" + newerBuildID, 0, false},
		{"legacy installed, malformed latest", "v1.10.0", "build-garbage", 0, false},
		{"legacy installed, dev latest", "v1.10.0", "dev", 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			order, comparable := compareVersions(tc.installed, tc.latest)
			if order != tc.order || comparable != tc.comparable {
				t.Fatalf("compareVersions(%q, %q) = (%d, %v), want (%d, %v)",
					tc.installed, tc.latest, order, comparable, tc.order, tc.comparable)
			}
		})
	}
}

func TestReleaseCheckBuilds(t *testing.T) {
	cases := []struct {
		name, current, body string
		want                CheckStatus
		detail              string
	}{
		{"installed build behind", "build-" + olderBuildID, `{"tag_name":"build-` + newerBuildID + `"}`, CheckFail, "is older than the newest build"},
		{"installed build current", "build-" + newerBuildID, `{"tag_name":"build-` + newerBuildID + `"}`, CheckPass, "matches the newest build"},
		{"installed build ahead", "build-" + newerBuildID, `{"tag_name":"build-` + olderBuildID + `"}`, CheckWarn, "is newer than the newest published build"},
		{"legacy behind a build", "v1.10.0", `{"tag_name":"build-` + newerBuildID + `"}`, CheckFail, "is older than the newest build"},
		{"build ahead of legacy latest", "build-" + newerBuildID, `{"tag_name":"v1.10.1"}`, CheckWarn, "is newer than the newest published build"},
		{"legacy latest still checked", "v1.10.0", `{"tag_name":"v1.10.1"}`, CheckFail, "is older than the newest build"},
		{"malformed build latest", "build-" + newerBuildID, `{"tag_name":"build-garbage"}`, CheckWarn, "did not name a published build"},
		{"prerelease build", "build-" + olderBuildID, `{"tag_name":"build-` + newerBuildID + `","prerelease":true}`, CheckWarn, "did not name a published build"},
		{"draft build", "build-" + olderBuildID, `{"tag_name":"build-` + newerBuildID + `","draft":true}`, CheckWarn, "did not name a published build"},
		{"malformed installed build", "build-garbage", `{"tag_name":"build-` + newerBuildID + `"}`, CheckWarn, "not a published build, so freshness cannot be checked"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write([]byte(tc.body))
			}))
			defer s.Close()
			r := releaseCheck(context.Background(), tc.current, s.URL, s.Client())
			if r.Status != tc.want || !strings.Contains(r.Detail, tc.detail) {
				t.Fatalf("status %s detail %q, want %s containing %q", r.Status, r.Detail, tc.want, tc.detail)
			}
			if tc.want == CheckPass && strings.Contains(r.Remediation, "af update") {
				t.Fatalf("a current build was told to update: %q", r.Remediation)
			}
		})
	}
}

// buildTestArchive is a release tarball whose single top level directory is
// root, the shape every published archive has.
func buildTestArchive(t *testing.T, root string) []byte {
	t.Helper()
	var b bytes.Buffer
	gz := gzip.NewWriter(&b)
	tw := tar.NewWriter(gz)
	for _, file := range []string{"af", "runner/src/main.ts", "runner/package.json", "runner/package-lock.json"} {
		body := "new " + file
		if err := tw.WriteHeader(&tar.Header{Name: root + "/" + file, Size: int64(len(body)), Mode: 0755, Typeflag: tar.TypeReg}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// updateAgainst runs performUpdate on a fake release source that publishes one
// release with the given metadata. It returns the result, the error, every
// path the source was asked for, and the installed binary's path.
func updateAgainst(t *testing.T, current, tag string, draft, prerelease bool) (updateResult, []string, string, error) {
	t.Helper()
	executable, _ := updateInstallation(t)
	archiveName := "antifailure_" + bareVersion(tag) + "_linux_amd64"
	archive := buildTestArchive(t, archiveName)
	sum := sha256.Sum256(archive)
	metadata := fmt.Sprintf(`{"tag_name":%q,"draft":%t,"prerelease":%t}`, tag, draft, prerelease)

	var mu sync.Mutex
	var requested []string
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		requested = append(requested, r.URL.Path)
		mu.Unlock()
		switch r.URL.Path {
		case "/latest":
			_, _ = fmt.Fprint(w, metadata)
		case "/" + tag + "/checksums.txt":
			_, _ = fmt.Fprintf(w, "%x  %s.tar.gz\n", sum, archiveName)
		case "/" + tag + "/" + archiveName + ".tar.gz":
			_, _ = w.Write(archive)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer s.Close()
	result, err := performUpdate(context.Background(), executable, "", current, "linux", "amd64", s.URL+"/latest", s.URL, s.Client(), false)
	mu.Lock()
	defer mu.Unlock()
	return result, append([]string(nil), requested...), executable, err
}

func TestUpdateFromLegacyToBuild(t *testing.T) {
	tag := "build-" + newerBuildID
	result, requested, executable, err := updateAgainst(t, "v1.10.0", tag, false, false)
	if err != nil {
		t.Fatalf("a legacy install did not update to a build: %v", err)
	}
	if !result.Applied || result.Version != tag {
		t.Fatalf("update result %+v, want applied to %s", result, tag)
	}
	binary, _ := os.ReadFile(executable)
	if string(binary) != "new af" {
		t.Fatalf("binary was not replaced: %q", binary)
	}
	want := "/" + tag + "/antifailure_" + newerBuildID + "_linux_amd64.tar.gz"
	if !containsPath(requested, want) {
		t.Fatalf("the archive was not fetched from the build directory: requested %v, want %s", requested, want)
	}
}

func TestUpdateFromOlderBuildToNewerBuild(t *testing.T) {
	tag := "build-" + newerBuildID
	result, _, executable, err := updateAgainst(t, "build-"+olderBuildID, tag, false, false)
	if err != nil {
		t.Fatalf("an older build did not update to a newer one: %v", err)
	}
	if !result.Applied {
		t.Fatalf("update not applied: %+v", result)
	}
	binary, _ := os.ReadFile(executable)
	if string(binary) != "new af" {
		t.Fatalf("binary was not replaced: %q", binary)
	}
}

func TestUpdateRefusesToDowngradeToOlderBuild(t *testing.T) {
	result, requested, executable, err := updateAgainst(t, "build-"+newerBuildID, "build-"+olderBuildID, false, false)
	if err == nil || !strings.Contains(err.Error(), "the installed build is newer than the newest published build; refusing to downgrade") {
		t.Fatalf("a newer build was not refused as a downgrade: %v", err)
	}
	if result.Applied {
		t.Fatal("a refused downgrade reported as applied")
	}
	if containsPath(requested, "/build-"+olderBuildID+"/antifailure_"+olderBuildID+"_linux_amd64.tar.gz") {
		t.Fatal("the older build's archive was downloaded before the refusal")
	}
	binary, _ := os.ReadFile(executable)
	if string(binary) != "old binary" {
		t.Fatal("a refused downgrade changed the binary")
	}
}

func TestUpdateOfEqualBuildIsANoOp(t *testing.T) {
	tag := "build-" + newerBuildID
	result, requested, executable, err := updateAgainst(t, tag, tag, false, false)
	if err != nil {
		t.Fatalf("the current build should be a no-op: %v", err)
	}
	if result.Applied {
		t.Fatal("the current build was reinstalled")
	}
	if len(requested) != 1 || requested[0] != "/latest" {
		t.Fatalf("the current build fetched more than its release metadata: %v", requested)
	}
	binary, _ := os.ReadFile(executable)
	if string(binary) != "old binary" {
		t.Fatal("the current build changed the binary")
	}
}

func TestUpdateToLegacyLatestStillWorks(t *testing.T) {
	result, requested, _, err := updateAgainst(t, "v1.10.0", "v1.10.1", false, false)
	if err != nil {
		t.Fatalf("the legacy release path failed: %v", err)
	}
	if !result.Applied || result.Version != "v1.10.1" {
		t.Fatalf("legacy update result %+v", result)
	}
	if !containsPath(requested, "/v1.10.1/antifailure_1.10.1_linux_amd64.tar.gz") {
		t.Fatalf("legacy archive name changed: requested %v", requested)
	}
}

func TestUpdateRefusesMalformedBuildTag(t *testing.T) {
	result, requested, _, err := updateAgainst(t, "v1.10.0", "build-garbage", false, false)
	if err == nil || !strings.Contains(err.Error(), "did not name a published build or stable version") {
		t.Fatalf("a malformed build tag was not refused clearly: %v", err)
	}
	if result.Applied || len(requested) != 1 {
		t.Fatalf("a malformed build tag reached the download: %+v %v", result, requested)
	}
}

func TestUpdateRefusesPrereleaseAndDraftBuilds(t *testing.T) {
	tag := "build-" + newerBuildID
	for _, tc := range []struct {
		name              string
		draft, prerelease bool
	}{
		{"prerelease", false, true},
		{"draft", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			result, requested, _, err := updateAgainst(t, "v1.10.0", tag, tc.draft, tc.prerelease)
			if err == nil || !strings.Contains(err.Error(), "did not name a published build") {
				t.Fatalf("a %s build was not refused: %v", tc.name, err)
			}
			if result.Applied || len(requested) != 1 {
				t.Fatalf("a %s build reached the download: %+v %v", tc.name, result, requested)
			}
		})
	}
}

func containsPath(paths []string, want string) bool {
	for _, p := range paths {
		if p == want {
			return true
		}
	}
	return false
}

func TestParseBuildRejectsWhatCompareVersionsCannotOrder(t *testing.T) {
	for _, v := range []string{"build-garbage", "build-20261212-153045-1A2B3C4", "build-" + newerBuildID + " "} {
		if _, ok := parseBuild(v); ok {
			t.Fatalf("%q was accepted as a build", v)
		}
		if knownVersion(v) {
			t.Fatalf("%q was accepted as a known version", v)
		}
	}
}

// writeVersion prints the stamped version as the first token of the text
// rendering, and the JSON form carries version, commit and build date, so a
// build id changes the value and not the shape.
func TestStampedBuildIdIsTheWholeVersionToken(t *testing.T) {
	savedVersion, savedCommit, savedDate := Version, Commit, BuildDate
	t.Cleanup(func() { Version, Commit, BuildDate = savedVersion, savedCommit, savedDate })
	Version = newerBuildID
	Commit = "1a2b3c4d5e6f708192a3b4c5d6e7f8091a2b3c4d"
	BuildDate = "2026-12-12T15:30:45Z"

	var text bytes.Buffer
	textEnv := &Env{Out: NewOutput(&text, &text)}
	if err := writeVersion(context.Background(), textEnv, false); err != nil {
		t.Fatal(err)
	}
	first := strings.Fields(strings.SplitN(text.String(), "\n", 2)[0])
	if len(first) < 2 || first[0] != "antifailure" || first[1] != newerBuildID {
		t.Fatalf("the first line does not carry the build id as its own token: %q", text.String())
	}

	var short bytes.Buffer
	shortEnv := &Env{Out: NewOutput(&short, &short)}
	if err := writeVersion(context.Background(), shortEnv, true); err != nil {
		t.Fatal(err)
	}
	if short.String() != newerBuildID+"\n" {
		t.Fatalf("short form = %q, want the build id alone", short.String())
	}

	var js bytes.Buffer
	jsonEnv := &Env{Out: NewOutput(&js, &js)}
	jsonEnv.Out.Format = FormatJSON
	if err := writeVersion(context.Background(), jsonEnv, false); err != nil {
		t.Fatal(err)
	}
	var info VersionInfo
	if err := json.Unmarshal(js.Bytes(), &info); err != nil {
		t.Fatalf("the JSON form is not an object: %v: %s", err, js.String())
	}
	if info.Version != newerBuildID || info.Commit != Commit || info.BuildDate != BuildDate {
		t.Fatalf("the JSON form lost a field: %+v", info)
	}
}
