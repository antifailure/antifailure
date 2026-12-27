package change

import (
	"fmt"
	"strings"
)

// MaxNames is how many files one line of a report names. A comment on GitHub ends
// at 65,536 characters.
const MaxNames = 200

// NamesNote is the line that names files no check has read, and why.
//
// Up to MaxNames of them are all named, and the line can hold nothing back. Of
// more, so many are named with the count of the rest. Nobody can look for the
// others then, so the line begins with words that no report takes for a normal
// limit, and the change is not called ready.
func NamesNote(why string, names []string) string {
	if len(names) <= MaxNames {
		return why + ": " + Names(names)
	}
	return fmt.Sprintf("%d files are more than this report can name, so this is not a clean bill: %s: %s",
		len(names), why, Names(names))
}

// Names are the first MaxNames, with the count of the rest.
func Names(names []string) string {
	if len(names) <= MaxNames {
		return strings.Join(names, ", ")
	}
	return fmt.Sprintf("%s, and %d more", strings.Join(names[:MaxNames], ", "), len(names)-MaxNames)
}
