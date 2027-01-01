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

// RawShapeForTest exposes the permutation before the privacy guard.
func RawShapeForTest(k *Key, c Column, v string) (string, bool) {
	if !numberedCode.MatchString(v) {
		return "", true
	}
	return remapShape(k.Sub(c), v, len(c.codePrefix)), unsafeShape(v)
}
