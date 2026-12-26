package cli

import (
	"fmt"

	"github.com/antifailure/antifailure/engine/internal/detect"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// useImage answers a question about a published image: the draft builds the
// service from the checkout until somebody says the image is not theirs.
func useImage(m *schema.Manifest, q detect.Question, answer string) bool {
	if answer == detect.AnswerCheckout {
		return true
	}
	if answer != q.Image {
		return false
	}
	for i := range m.Services {
		if s := &m.Services[i]; "service."+s.Name+".image" == q.ID {
			// The command, the directory and the migration describe this
			// repository's build, and the image brings its own.
			s.Build = &schema.Build{Strategy: schema.BuildImage, Image: answer, External: true}
			s.Command, s.Path, s.Migrate = "", "", ""
			return true
		}
	}
	return false
}

// InitWithheld is a service that was left out because its image holds a secret.
type InitWithheld struct {
	Service string `json:"service,omitempty"`
	File    string `json:"file"`
}

func withheldServices(findings []detect.Finding) []InitWithheld {
	var out []InitWithheld
	for _, f := range detect.OfKind(findings, detect.KindWithheld) {
		out = append(out, InitWithheld{Service: f.Subject, File: f.Evidence})
	}
	return out
}

// imageSources says which services were moved from a published image to the
// checkout, which ones still run an image nothing here builds, and which could
// not be drafted because the image's name holds a secret. af init and af setup
// both print it, and it is data on detect.Result for anything else.
func imageSources(res *detect.Result) []initExtra {
	var out []initExtra
	for _, p := range res.Published {
		out = append(out, initExtra{StyleDim, fmt.Sprintf(
			"%s is built from this repository. The compose file runs %s, which is your last release and "+
				"does not contain your change. %s", p.Service, p.Image, p.Why)})
	}
	for _, s := range res.Draft.Services {
		if s.Build != nil && s.Build.Strategy == schema.BuildImage {
			out = append(out, initExtra{StyleWarn, fmt.Sprintf(
				"%s runs the published image %s. A change in this repository does not reach it.",
				s.Name, s.Build.Image)})
		}
	}
	for _, f := range detect.OfKind(res.Findings, detect.KindWithheld) {
		out = append(out, initExtra{StyleWarn, fmt.Sprintf(
			"%s was left out. %s Take it out of the file, then add the service.", f.Subject, f.Detail)})
	}
	return out
}
