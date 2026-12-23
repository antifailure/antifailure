package golden_test

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/golden"
)

// Each store redacted the address it printed and then wrapped url.Parse's own
// error beside it, and that error quotes the address whole. A storage URL with
// one wrong character printed its shared access signature or its password
// twice, once hidden and once not.
func TestAStorageURLThatDoesNotParseIsRefusedWithoutItsCredential(t *testing.T) {
	for _, c := range []struct {
		name   string
		kind   golden.Kind
		url    string
		secret string
	}{
		{"azure_blob", golden.KindAzureBlob,
			"https://acct.blob.core.windows.net:44x3/goldens?sv=2024-01-01&sig=Az5Sig9Qw", "Az5Sig9Qw"},
		{"s3", golden.KindS3, "https://AKIDEXAMPLE:S3Sec9Kw@minio.example.test:9x0/goldens", "S3Sec9Kw"},
		{"gcs", golden.KindGCS, "https://svc:Gc5Pass8@storage.example.test:9x0/goldens", "Gc5Pass8"},
		{"local", golden.KindLocal, "file://user:Lc4Pass7@host.example.test:9x0/tmp/goldens", "Lc4Pass7"},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, err := golden.OpenStore(c.kind, c.url, nil, nil)
			require.Error(t, err)
			require.NotContains(t, err.Error(), c.secret)
			require.Contains(t, err.Error(), "invalid port", "the refusal no longer says what is wrong")
		})
	}
}

// A request that gets no answer is reported with the container's redacted
// address: no part of the signature, the container still named, and the
// reason still there for errors.Is.
//
// The context is already over, which stands for an interrupted refresh and is
// also why nothing leaves this machine: the client gives up before it looks the
// host up.
func TestAnAzureRequestThatGetsNoAnswerIsReportedWithoutItsSignature(t *testing.T) {
	store, err := golden.OpenStore(golden.KindAzureBlob,
		"https://acct.blob.core.windows.net/goldens?sv=2024-01-01&sp=rwdl&sig=Az5Sig9Qw", nil, nil)
	require.NoError(t, err)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	_, listErr := store.List(ctx, "")
	_, getErr := store.Get(ctx, "gv_1/dump.pgcustom")
	for name, err := range map[string]error{
		"list":   listErr,
		"put":    store.Put(ctx, "gv_1/dump.pgcustom", 4, strings.NewReader("dump")),
		"get":    getErr,
		"delete": store.Delete(ctx, "gv_1/dump.pgcustom"),
	} {
		t.Run(name, func(t *testing.T) {
			require.Error(t, err)
			require.NotContains(t, err.Error(), "Az5Sig9Qw")
			require.NotContains(t, err.Error(), "sig=")
			// What is left still says which container and why, which is what
			// somebody reading it needs.
			require.Contains(t, err.Error(), "https://acct.blob.core.windows.net/goldens")
			require.ErrorIs(t, err, context.Canceled)
		})
	}
}
