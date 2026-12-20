package livekey_test

import (
	"encoding/base64"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/pkg/livekey"
)

// A single base64 run carries two encoded PEM headers with the Azurite
// development account sitting between them in the plaintext, followed by a
// real Azure storage account key. The whole decode excuses the key because
// devstoreaccount1 precedes it, but a tail decode beginning at the second
// header would not see the excuse. covered() skips that tail on the argument
// that a key in the tail was in the whole, which was scanned; that argument is
// false for unless excuses, so the finding must still be reported.
func TestScan_EncodedAzureKeyBesideExcusingMarkerIsStillFound(t *testing.T) {
	t.Parallel()
	// Assembled at runtime so the source itself holds no literal header or key.
	header := pemHeader
	excuse := "dev" + "storeaccount1"
	key := fake("", 86, base64s)
	plaintext := header + "\n" + excuse + "\n" + header + "\n" + "AccountKey=" + key + "=="
	body := base64.StdEncoding.EncodeToString([]byte(plaintext))

	found := livekey.Scan(body, "a request body")
	require.NotEmpty(t, found, "an encoded Azure key beside an excusing marker is still a live key")
	require.Contains(t, found, livekey.Finding{
		Provider: "Azure storage account key",
		Prefix:   "AccountKey=",
		Where:    "a request body",
	})
}
