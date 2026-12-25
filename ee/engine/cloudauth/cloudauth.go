// Package cloudauth holds the three ways this product proves who it is to a
// cloud, with no vendor SDK anywhere in the credential path.
//
// Not MIT. Covered by the Antifailure Enterprise License; see ee/LICENSE.md.
//
// It was extracted from ee/engine/secrets, where AWS Signature Version 4, the
// Google metadata and service account exchange, and the Microsoft Entra client
// credentials flow were written once each for the three secret stores. Nothing
// about any of them is specific to reading a secret. A managed Postgres
// provider signs the same way, a runtime that pulls an image signs the same
// way, and every one of those lanes would otherwise write a fourth, a fifth and
// a sixth copy of a signing algorithm where a single wrong byte is a 403 that
// reads like a wrong password.
//
// The reason there is no SDK here is the same reason there was none there.
// Reading a secret, or minting a database token, is one signed request to one
// endpoint. The SDK that would do it brings roughly a hundred packages into a
// module whose whole purpose is holding credentials, and every one of them is
// code with access to them. Signature Version 4 is about a hundred lines of a
// documented algorithm that has not changed since 2012, and it is verified here
// against the worked example AWS publishes rather than against our own idea of
// it. The equivalent for Google and for Azure is an OAuth exchange over forms.
//
// Everything in this package is standard library only, and there is a test that
// fails if that stops being true.
package cloudauth

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
)

// ErrRejected reports that the far end refused the credential rather than
// refusing the request.
//
// The distinction is what drives the one refresh rule in ee/engine/secrets: a
// 404 is a miss, a 500 is a service having a bad day, and a 401 is the one case
// where trying again with the same credential is pointless and trying again
// with a new one might work.
//
// The wording is load bearing and is not to be tidied. ee/engine/secrets
// re-exports this exact value so that errors.Is keeps working across the
// package boundary, and it trims this sentence off the front of the detail it
// renders as AF-SEC-002, by matching the text.
var ErrRejected = errors.New("the store rejected the credential")

// ErrNotConfigured reports a credential source that was asked for and never
// given what it needs.
//
// Carried separately so that a caller can say "no key was found in any of the
// four places" rather than reporting a connection failure to an empty host.
var ErrNotConfigured = errors.New("not configured")

// Wrap is the shape every credential path uses to report a refusal, so the
// distinction between a rejected credential and an unreachable service is made
// in one place rather than once per cloud.
func Wrap(kind error, format string, args ...any) error {
	return fmt.Errorf("%w: %s", kind, fmt.Sprintf(format, args...))
}

// errorCode reads the one word a service gives for a refusal, out of either of
// the two documents a cloud sends one in.
//
// A resource API answers with "error" as an object and the word in a field of
// it, which Azure calls code and Google calls status. A token endpoint is
// OAuth 2.0, where RFC 6749 section 5.2 makes "error" itself the word, as a
// string. Microsoft Entra and Google's token endpoint both follow that, and
// read as an object a string does not decode at all, so a refused service
// principal or service account was reported as having no code: the one part of
// the refusal that tells a wrong secret from a wrong tenant, dropped at the
// endpoint where that question is asked.
//
// The string is taken only when it is shaped like a code: letters, digits,
// and the underscore, dot and hyphen the services' codes are written with.
// Whatever answered may be a proxy with a sentence to say, and a sentence, a
// path or a resource name can quote the request.
func errorCode(body []byte, field string) string {
	var payload struct {
		Error json.RawMessage `json:"error"`
	}
	if json.Unmarshal(body, &payload) != nil {
		return ""
	}
	var word string
	if json.Unmarshal(payload.Error, &word) == nil {
		if !codeShaped.MatchString(word) {
			return ""
		}
		return word
	}
	// A struct of the one field rather than a map, so its name is matched
	// without regard to case, as the readers this replaced matched it, and a
	// sibling of another type (Google's numeric code) does not stop the decode.
	if field == "status" {
		var object struct {
			Status string `json:"status"`
		}
		if json.Unmarshal(payload.Error, &object) != nil {
			return ""
		}
		return object.Status
	}
	var object struct {
		Code string `json:"code"`
	}
	if json.Unmarshal(payload.Error, &object) != nil {
		return ""
	}
	return object.Code
}

// codeShaped is what errorCode accepts as a code given as a plain string.
var codeShaped = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,64}$`)
