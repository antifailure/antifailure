package supply

import (
	"errors"
	"fmt"
	"strings"
)

// Keep the first ten reasons across all files and both revisions. Count the
// rest without constructing a message for each unread requirement.
type problems struct {
	messages []string
	total    int
}

const maxReasons = 10

func (p *problems) note(file, why string) {
	p.total++
	if len(p.messages) < maxReasons {
		p.messages = append(p.messages, file+": "+why)
	}
}

func (p *problems) add(err error) {
	if err == nil {
		return
	}
	var group *problems
	if errors.As(err, &group) {
		p.total += group.total
		p.messages = append(p.messages, group.messages[:min(len(group.messages), maxReasons-len(p.messages))]...)
		return
	}
	p.total++
	if len(p.messages) < maxReasons {
		p.messages = append(p.messages, err.Error())
	}
}

func (p *problems) err() error {
	if p.total == 0 {
		return nil
	}
	return p
}

func (p *problems) Error() string {
	text := strings.Join(p.messages, "\n")
	if left := p.total - len(p.messages); left > 0 {
		text += fmt.Sprintf("\nand %d more", left)
	}
	return text
}
