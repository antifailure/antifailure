package docker

import (
	"encoding/base64"
	"strconv"
	"strings"

	"github.com/antifailure/antifailure/engine/internal/dockerutil"
)

// maxLabel stays under the 65535 bytes that Docker allows for one line of a commit, with
// room for the name of the label.
const maxLabel = 60000

// attestationLabels writes the signed record as one label, or as several when it is long:
// name, name.1, name.2. The first one then ends in "+" and the number of parts, which is no
// base64, so an older af reads the copy as unverified and never half of the record.
func attestationLabels(attestation string) []string {
	text := base64.StdEncoding.EncodeToString([]byte(attestation))
	var parts []string
	for len(text) > maxLabel {
		parts, text = append(parts, text[:maxLabel]), text[maxLabel:]
	}
	parts = append(parts, text)
	if len(parts) > 1 {
		parts[0] += "+" + strconv.Itoa(len(parts)) + "."
	}
	for i, part := range parts {
		name := dockerutil.LabelAttestation
		if i > 0 {
			name += "." + strconv.Itoa(i)
		}
		parts[i] = "LABEL " + name + "=" + part
	}
	return parts
}

// attestationFrom joins the record again. A part that is missing means no record.
func attestationFrom(labels map[string]string) string {
	text := labels[dockerutil.LabelAttestation]
	if body, ok := strings.CutSuffix(text, "."); ok {
		at := strings.LastIndexByte(body, '+')
		if at < 0 {
			return ""
		}
		parts, err := strconv.Atoi(body[at+1:])
		if err != nil {
			return ""
		}
		text = body[:at]
		for i := 1; i < parts; i++ {
			part := labels[dockerutil.LabelAttestation+"."+strconv.Itoa(i)]
			if part == "" {
				return ""
			}
			text += part
		}
	}
	decoded, err := base64.StdEncoding.DecodeString(text)
	if err != nil {
		return ""
	}
	return string(decoded)
}
