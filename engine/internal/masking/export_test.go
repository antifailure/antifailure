package masking

// Exported helpers for testing unexported functions in checkparse.go.

// EnumeratedColumn is the exported version of enumeratedColumn for testing.
func EnumeratedColumn(def string) (string, bool) {
	return enumeratedColumn(def)
}

// CheckMentionsNull is the exported version of checkMentionsNull for testing.
func CheckMentionsNull(def string) bool {
	return checkMentionsNull(def)
}
