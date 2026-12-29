package env

import (
	"context"
	"encoding/base64"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/redact"
	"github.com/antifailure/antifailure/engine/internal/secrets"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// brokenSource cannot look up one name, does not have another and has the rest.
type brokenSource struct{}

func (brokenSource) Name() string                             { return "broken" }
func (brokenSource) Available(context.Context) (bool, string) { return true, "" }
func (brokenSource) Lookup(_ context.Context, name string) (secrets.Value, bool, error) {
	switch name {
	case "BROKEN_KEY":
		return secrets.Value{}, false, secrets.ErrKeyringUnavailable
	case "MISSING_KEY":
		return secrets.Value{}, false, nil
	case "SHORT_KEY":
		return secrets.New("hunt3r"), true, nil
	case "WORD_KEY":
		return secrets.New("plum-rose"), true, nil
	case "DB_URL":
		return secrets.New("postgres://app:rosebud-tulip-9@db/shop"), true, nil
	case "SHORT_DB_URL":
		return secrets.New("postgres://app:rose9@db.shop.test/shop"), true, nil
	}
	return secrets.New("marigold-orchard-plum"), true, nil
}

// A value that nobody has set is ordinary. One that could not be looked up can stand in
// the code without anybody knowing it, so it is named.
func TestRegisterSecrets_NamesWhatCouldNotBeLookedUp(t *testing.T) {
	t.Parallel()
	o := &Orchestrator{opts: Options{Secrets: secrets.NewChain(brokenSource{}), Manifest: &schema.Manifest{Services: []schema.Service{
		{Name: "web", Env: []schema.EnvVar{{Name: "BROKEN_KEY"}, {Name: "MISSING_KEY"}, {Name: "GOOD_KEY"}}},
		{Name: "api", Env: []schema.EnvVar{{Name: "BROKEN_KEY"}}},
	}}}}
	known := redact.New()
	notes := o.RegisterSecrets(context.Background(), known)
	require.Equal(t, []string{"the value of BROKEN_KEY could not be looked up, so it was not known when secrets were hidden from the code reviewer's model"}, notes)
	require.NotContains(t, known.String("x marigold-orchard-plum y"), "marigold")
}

// A value that is too short to be looked for is named too, and so is one with such a
// password in it. The password of a connection string is known by itself.
func TestRegisterSecrets_NamesWhatIsTooShort(t *testing.T) {
	t.Parallel()
	o := &Orchestrator{opts: Options{Secrets: secrets.NewChain(brokenSource{}), Manifest: &schema.Manifest{Services: []schema.Service{
		{Name: "web", Env: []schema.EnvVar{{Name: "SHORT_KEY"}, {Name: "WORD_KEY"}, {Name: "DB_URL"}, {Name: "SHORT_DB_URL"}}},
	}}}}
	known := redact.New()
	notes := o.RegisterSecrets(context.Background(), known)
	const short = " is too short to be looked for, so it may not have been hidden from the code reviewer's model"
	require.Equal(t, []string{"the value of SHORT_DB_URL" + short, "the value of SHORT_KEY" + short}, notes)
	require.NotContains(t, known.String("x rosebud-tulip-9 y"), "rosebud")
	hidden := func(text string) string {
		return known.Mark(text, func(string, string, int, int) string { return "#" })
	}
	require.Equal(t, "x # y", hidden("x plum-rose y"), "nine signs are looked for as a whole word")
}

// storedAs has one value, as somebody stored it.
type storedAs string

func (storedAs) Name() string                             { return "stored" }
func (storedAs) Available(context.Context) (bool, string) { return true, "" }
func (s storedAs) Lookup(context.Context, string) (secrets.Value, bool, error) {
	return secrets.New(string(s)), true, nil
}

// A secret that came from a file or from echo ends in a line break that nobody sees, and
// the code has it without one.
func TestRegisterSecrets_KnowsASecretWithoutTheSpaceAroundIt(t *testing.T) {
	t.Parallel()
	mark := func(string, string, int, int) string { return "#" }
	for _, end := range []string{"", "\n", "\r\n", " ", "\n\n"} {
		for stored, inCode := range map[string][]string{
			"plum-rose":                               {"plum-rose"},
			"plum-rose-13":                            {"plum-rose-13"},
			"postgres://app:plum%26rose@db/shop":      {"plum%26rose", "plum&rose"},
			"postgres://app:plum%26rose-13@db/shop":   {"plum%26rose-13", "plum&rose-13"},
			"host=db user=app password=plum-rose":     {"plum-rose"},
			"host=db password='plum-rose-13 ' user=a": {"plum-rose-13"},
		} {
			o := &Orchestrator{opts: Options{Secrets: secrets.NewChain(storedAs(stored + end)), Manifest: &schema.Manifest{Services: []schema.Service{
				{Name: "web", Env: []schema.EnvVar{{Name: "A_KEY"}}},
			}}}}
			known := redact.New()
			require.Empty(t, o.RegisterSecrets(context.Background(), known), "%q", stored+end)
			for _, value := range inCode {
				require.Equal(t, "call(#, 1)\nnext()", known.Mark("call("+value+", 1)\nnext()", mark), "%q", stored+end)
				require.Equal(t, "call #\nnext()", known.Mark("call "+value+"\nnext()", mark), "%q takes no line break with it", stored+end)
			}
			if stored == "plum-rose-13" {
				require.Equal(t, "call(#)", known.Mark("call("+base64.RawStdEncoding.EncodeToString([]byte(stored+end))+")", mark), "%q", stored+end)
			}
		}
		for stored, notes := range map[string]int{"hunt3r9": 1, "": 0, "postgres://app:@db/shop": 0, "postgres://app:rose9@db/shop": 1, "postgres://app:plum%23r@db/shop": 1} {
			o := &Orchestrator{opts: Options{Secrets: secrets.NewChain(storedAs(stored + end)), Manifest: &schema.Manifest{Services: []schema.Service{
				{Name: "web", Env: []schema.EnvVar{{Name: "A_KEY"}}},
			}}}}
			require.Len(t, o.RegisterSecrets(context.Background(), redact.New()), notes, "%q", stored+end)
		}
	}
}
