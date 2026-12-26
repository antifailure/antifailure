package servicehealth

import (
	"bytes"
	"context"
	"encoding/binary"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/redact"
	"github.com/antifailure/antifailure/engine/internal/runtime/logline"
	"github.com/antifailure/antifailure/engine/pkg/provider"
)

// dockerLog is a container's log as Docker sends it, entry by entry. An entry is
// one line, or one piece of a line that Docker broke, and has a time of its own.
type dockerLog struct {
	in      provider.ServiceInstance
	entries []string
	shown   int
}

func (d *dockerLog) ServiceInstances(context.Context, string) ([]provider.ServiceInstance, error) {
	return []provider.ServiceInstance{d.in}, nil
}

func (d *dockerLog) ServiceLog(_ context.Context, _ string, in provider.ServiceInstance, _ bool,
	from provider.LogPosition, line func(time.Time, string) error,
) (provider.LogPosition, error) {
	var log bytes.Buffer
	for i, e := range d.entries[:d.shown] {
		frame := func(stream byte, text string) {
			head := make([]byte, 8)
			head[0] = stream
			binary.BigEndian.PutUint32(head[4:], uint32(len(text)))
			log.Write(head)
			log.WriteString(text)
		}
		stamp := func(ms int) string { return t0.Add(time.Duration(ms)*time.Millisecond).Format(time.RFC3339Nano) + " " }
		frame(1, stamp(10*i+1)+e)
		// The other stream goes on while a line of this one is unfinished.
		frame(2, stamp(10*i+2)+"beside it\n")
	}
	return logline.ReadDocker(&log, from, !in.Running, line)
}

// Each kind of secret, divided at every place between two entries and between
// two looks. No piece of it that is long enough to matter may be kept.
func TestASecretDividedAnywhereIsNotKept(t *testing.T) {
	const (
		plain  = "hunter2-not-a-real-one"
		tabbed = "left-half-of-it\tright-half-of-it"
		three  = "first-line-of-it-4711\nsecond-line-of-it-0815\nthird-line-of-it-2323"
		body   = "MIIEvQIBADANBgkqhkiG9w0BAQEFAASCBKcwggSjAgEAAoIBAQC7VJTUt9Us8cKj"
		short  = "c2hvcnQgbGFzdA=="
		begin  = "-----BEGIN PRIVATE KEY-----"
		end    = "-----END PRIVATE KEY-----"
	)
	for name, c := range map[string]struct {
		log     string
		secrets []string
	}{
		"a registered value":           {"token " + plain + " used", []string{plain}},
		"with a colour code":           {"token hunter2-\x1b[31mnot-a-\x1b[0mreal-one used", []string{plain}},
		"with a tab in it":             {"token " + tabbed + " used", []string{"left-half-of-it", "right-half-of-it"}},
		"of three lines":               {three, strings.Split(three, "\n")},
		"a private key":                {begin + "\n" + body + "\n" + short + "\n" + end, []string{body, short}},
		"two keys run together":        {begin + "\n" + body + "\n" + short + end + begin + "\n" + body + "\n" + short + "\n" + end, []string{body, short}},
		"two keys on one line":         {begin + body + short + end + begin + body + short + end, []string{body, short}},
		"the end of a key and another": {short + end + begin + "\n" + body + "\n" + end, []string{body, short}},
	} {
		t.Run(name, func(t *testing.T) {
			for at := 1; at < len(c.log); at++ {
				for _, later := range []bool{false, true} {
					red := redact.New()
					for _, s := range []string{plain, tabbed, three} {
						require.True(t, red.Register(s))
					}
					var entries []string
					for _, part := range []string{c.log[:at], c.log[at:] + "\n"} {
						entries = append(entries, strings.SplitAfter(part, "\n")...)
					}
					entries = append(entries, "TypeError: x is not a function\n")
					d := &dockerLog{in: running("s", "worker"), entries: entries}
					w := Watch(d, "env", func() time.Time { return t0 }, red.String)
					w.Look(context.Background(), Repeated)
					if later {
						// A look that ends in the middle of the line.
						d.shown = len(strings.SplitAfter(c.log[:at], "\n"))
						w.Look(context.Background(), Repeated)
					}
					d.shown = len(entries)
					d.in = ended("s", "worker", 1, 1)
					w.Look(context.Background(), Repeated)

					r := w.Reading()
					all := kept(r) + strings.Join(w.tracks["s"].tail, "\n")
					for _, s := range c.secrets {
						for i := 0; i+8 <= len(s); i++ {
							require.NotContains(t, all, s[i:i+8], "divided at %d, in two looks: %v", at, later)
						}
					}
					require.Contains(t, r.Events[0].Lines, "TypeError: x is not a function")
				}
			}
		})
	}
}
