package livekey_test

import (
	"encoding/base64"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/pkg/livekey"
)

// The sidecar scans every request body it inspects, up to eight megabytes, and
// the application under test writes those bodies. A body that was nothing but
// an encoded marker repeated made every marker walk and decode most of the body
// again: one megabyte took about a minute, so one request stalled the
// sidecar's egress for everybody. Each byte is now read a bounded number of
// times, so the time grows with the body and not with its square. Each case
// takes well under a second here; the limit leaves room for the race
// detector, which CI runs this under, and is still a sixth of the old cost.
func TestScan_RepeatedEncodedMarkersCostLinearTime(t *testing.T) {
	pkcs8 := pemHeader + "\n" + fake("", 64, base64s) + "\n" + pemFooter
	header := base64.StdEncoding.EncodeToString([]byte(pemHeader + "\n" + pemHeader + "\n"))
	for name, unit := range map[string]string{
		"the bare marker":                  "LS0tLS1CRUdJ",
		"the other two alignments":         "LS0tQkVHSU4gLS0tLUJFR0lO",
		"a whole encoded private header":   header,
		"encoded keys back to back":        encoded(pkcs8),
		"markers each followed by padding": "LS0tLS1CRUdJ=",
	} {
		body := strings.Repeat(unit, (1<<20)/len(unit))
		start := time.Now()
		livekey.Scan(body, "a request body")
		took := time.Since(start)
		t.Logf("%s, %d bytes: %s", name, len(body), took)
		require.Less(t, took, 10*time.Second, "%s: a megabyte of repeated markers took %s", name, took)
	}
}

// What the repeats are skipped for is only ever a reread: a key behind any
// number of decoys, in the same run or after padding, is still found.
func TestScan_AKeyBehindRepeatedMarkersIsStillFound(t *testing.T) {
	pkcs8 := pemHeader + "\n" + fake("", 64, base64s) + "\n" + pemFooter
	for name, body := range map[string]string{
		"after decoys in the same run": strings.Repeat("LS0tLS1CRUdJ", 4000) + encoded(pkcs8),
		"after padded decoys":          strings.Repeat(base64.StdEncoding.EncodeToString([]byte("x")), 2000) + encoded(pkcs8),
		"one byte in, after decoys":    strings.Repeat("LS0tQkVHSU4g", 3000) + base64.StdEncoding.EncodeToString([]byte("x"+pkcs8)),
		"second of two keys":           encoded(pemHeader+"\nAAAA\n"+pemFooter) + encoded(pkcs8),
	} {
		found := livekey.Scan(body, "a request body")
		require.NotEmpty(t, found, name)
		require.Equal(t, "Private key", found[0].Provider, name)
	}
}
