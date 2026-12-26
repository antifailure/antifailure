package advisories

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// acceptedFile lists the advisories a team has decided to live with. It is at
// the top of the repository.
const acceptedFile = "antifailure-advisories.yaml"

const dateLayout = "2006-01-02"

type acceptance struct {
	ID      string `yaml:"id"`
	Package string `yaml:"package"`
	Expires string `yaml:"expires"`
	Reason  string `yaml:"reason"`
}

// parseAccepted reads the list. An entry that does not say why, or until when,
// is not a decision: it is left out and named in problems.
func parseAccepted(raw []byte) (good []acceptance, problems []string) {
	var file struct {
		Allow []acceptance `yaml:"allow"`
	}
	dec := yaml.NewDecoder(bytes.NewReader(raw))
	dec.KnownFields(true)
	if err := dec.Decode(&file); err != nil && !errors.Is(err, io.EOF) {
		return nil, []string{"the file is not in the form this check reads"}
	}
	for i, a := range file.Allow {
		name := oneLine(a.ID)
		if name == "" {
			name = fmt.Sprintf("entry %d", i+1)
		}
		_, badDate := time.Parse(dateLayout, a.Expires)
		switch {
		case a.ID == "" || a.Package == "":
			problems = append(problems, name+" needs an id and a package")
		case strings.TrimSpace(a.Reason) == "":
			problems = append(problems, name+" gives no reason")
		case badDate != nil:
			problems = append(problems, name+" needs an expires date such as 2027-01-31")
		default:
			good = append(good, a)
		}
	}
	return good, problems
}

// over reports whether the last day of the acceptance has passed.
func (a acceptance) over(now time.Time) bool {
	day, err := time.Parse(dateLayout, a.Expires)
	return err != nil || !now.Before(day.AddDate(0, 0, 1))
}

func (a acceptance) about(v *vulnerability) bool {
	return normalName(v.ecosystem, a.Package) == v.name && slices.Contains(v.ids, a.ID)
}
