// Not MIT. Covered by the Antifailure Enterprise License; see ee/LICENSE.md.

package cloudauth

// The path, against the second example AWS publishes.
//
// The example in aws_test.go is a GET of /test.txt, and a path made of letters
// and a dot is the one kind of path every encoding agrees about. AWS publishes
// a second example beside it for the case that one cannot see: a PUT of an
// object whose key holds a dollar sign. The canonical request spells that
// character %24, whatever the request line spelled, and a signer that hashes
// the path the way a URL writes it produces a signature the store refuses.
//
// It reaches a customer through the audit archive. Every object key there
// starts with the prefix the operator chose, and a prefix such as
// source=antifailure, the key=value layout a partitioned query reads, has an
// equals sign in it.

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestSigV4EncodesThePathTheWayThePublishedExampleDoes(t *testing.T) {
	// Amazon S3 API Reference, Signature Version 4, "Example: PUT Object":
	// test$file.text into examplebucket on 24 May 2013.
	signed, err := SignV4(SigV4Request{
		Method: "PUT",
		URL:    "https://examplebucket.s3.amazonaws.com/test$file.text",
		Body:   []byte("Welcome to Amazon S3."),
		Headers: map[string]string{
			"Date":                "Fri, 24 May 2013 00:00:00 GMT",
			"x-amz-storage-class": "REDUCED_REDUNDANCY",
		},
		Region:  "us-east-1",
		Service: "s3",
		Credentials: AWSCredentials{
			AccessKeyID: exampleKeyID, SecretAccessKey: exampleSecret,
		},
		Now: time.Date(2013, 5, 24, 0, 0, 0, 0, time.UTC),
	})
	require.NoError(t, err)

	// The inputs first, so that a wrong signature below is the path and not a
	// body or a header list this test set up differently from the example.
	require.Equal(t, "44ce7dd67c959e0d3524ffac1771dfbba87d2b6b4b4e99e42034a8b803f8b072",
		signed["X-Amz-Content-Sha256"])
	require.Contains(t, signed["Authorization"],
		"SignedHeaders=date;host;x-amz-content-sha256;x-amz-date;x-amz-storage-class")

	require.Contains(t, signed["Authorization"],
		"Signature=98ad721746da40c64f1a55b78f14c238d841ea1380cd77a1b5971af0ece108bd",
		"the signature does not match the published example, so an object whose key "+
			"holds anything but letters, digits and - . _ ~ is refused")
}

func TestSigV4SignsOnePathHoweverItWasSpelled(t *testing.T) {
	// The store decodes the request line and encodes the key again, so the
	// signature has to be over the key and not over the spelling. A caller
	// that escaped the character and one that did not are the same request.
	sign := func(address string) string {
		signed, err := SignV4(SigV4Request{
			Method: "PUT", URL: address, Body: []byte(`{}`),
			Region: "eu-west-1", Service: "s3",
			Credentials: AWSCredentials{AccessKeyID: exampleKeyID, SecretAccessKey: exampleSecret},
			Now:         time.Date(2026, 8, 27, 0, 0, 0, 0, time.UTC),
		})
		require.NoError(t, err)
		return signatureOf(t, signed)
	}

	literal := sign("https://acme-audit.s3.eu-west-1.amazonaws.com/source=antifailure/2026/09/07/a b.json")
	escaped := sign("https://acme-audit.s3.eu-west-1.amazonaws.com/source%3Dantifailure/2026/09/07/a%20b.json")
	require.Equal(t, escaped, literal,
		"an equals sign in an object key signed differently from its own escaped form")
}

func TestSigV4EncodesEveryByteOutsideTheUnreservedSetOnce(t *testing.T) {
	// The spelling itself, written out from the rule AWS publishes for the
	// canonical URI: every byte outside A-Z a-z 0-9 - . _ ~ becomes % and two
	// upper case hexadecimal digits, and the slash between segments stays.
	//
	// The published example above holds one such byte, and %24 has no letter
	// in it, so on its own it cannot tell an upper case escape from a lower
	// case one, or an equals sign from a dollar sign. The test before this one
	// compares the signer with itself. These are the cases neither can see,
	// and each is a key the store would refuse if the signer spelled it any
	// other way.
	cases := []struct {
		path, want, why string
	}{
		{"/source=antifailure/2026/09/07/x.json", "/source%3Dantifailure/2026/09/07/x.json",
			"the audit archive's prefix, the key that met this"},
		{"/a$b&c+d,e:f;g=h@i", "/a%24b%26c%2Bd%2Ce%3Af%3Bg%3Dh%40i",
			"every character net/url leaves as it is in a path; a plus is a plus here, not a space"},
		{"/it's(a)*!", "/it%27s%28a%29%2A%21",
			"characters net/url keeps the way the address wrote them"},
		{"/a b", "/a%20b", "a space"},
		{"/a%3db", "/a%3Db", "an escape the address wrote in lower case"},
		{"/a%2520b", "/a%2520b", "a key holding a percent sign is decoded once, never twice"},
		{"/A-Z_a.z~09", "/A-Z_a.z~09", "the unreserved characters, the tilde among them, stay as they are"},
		{"/caf\u00e9", "/caf%C3%A9", "a character outside ASCII is its UTF-8 bytes"},
		{"/a//b/", "/a//b/", "S3 does not normalise a path, so empty segments stay"},
		{"/a%2Fb", "/a%2Fb",
			"an escaped slash stays escaped, as it did before segments were decoded: decoding one must not split it in two"},
		{"", "/", "an empty path is /"},
		{"/", "/", "the root, where every other AWS call made here is signed"},
	}
	for _, c := range cases {
		_, path, _, err := splitURL("https://acme-audit.s3.eu-west-1.amazonaws.com" + c.path)
		require.NoError(t, err, c.path)
		require.Equal(t, c.want, path, "%q: %s", c.path, c.why)
	}
}
