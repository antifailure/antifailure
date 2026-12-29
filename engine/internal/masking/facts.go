package masking

import "strings"

// KeptFacts describes what a migration can infer from a masked column.
// Null and Empty mean exactly the same rows are NULL or empty. Equal
// and Different compare non-null values within one mapping. Length says
// the character count cannot grow. For phone, postcode and string_fpe,
// JSON escapes can disappear, so Length cannot prove a minimum length.
// CharacterKinds includes signs, decimal points and digit
// positions. Smallest and Biggest mean the actual extrema are unchanged.
// CaseFolded qualifies Different: values that differ only in capital letters
// or in spaces around them become equal, and all others stay different.
type KeptFacts struct {
	Null, Empty            bool
	Equal, Different       bool
	Length, CharacterKinds bool
	Smallest, Biggest      bool
	CaseFolded             bool
}

// KeptFacts returns guarantees of the final replacement for this column.
// Comparisons use exact values, before any expression or custom collation.
// For joins, also check that the transforms and links agree. An unknown
// transform, a refused assignment or a computed column proves nothing.
func (a Assignment) KeptFacts() KeptFacts {
	if a.Problem != "" || a.Column.Generated {
		return KeptFacts{}
	}
	name := a.Transform
	if a.cascaded != "" {
		name = a.cascaded
	}
	if name == "" && a.Column.Type != "" {
		name = PreserveTransform
	}
	if _, ok := Lookup(name); !ok {
		return KeptFacts{}
	}

	// Every non-null input stays non-null, and the mapping is deterministic,
	// except when nullify erases the value.
	f := KeptFacts{Null: true, Equal: true}
	if strings.HasPrefix(name, patternPrefix) || strings.HasPrefix(name, "each:") {
		return f
	}
	switch name {
	case PreserveTransform:
		f.Smallest, f.Biggest = true, true
		f.Empty, f.Different = true, true
		f.Length, f.CharacterKinds = true, true
	case "empty_json", "empty_list", "empty_string":
		return f
	case "free_text":
		f.Empty, f.Length = true, true
	case "hash_hex":
		// The transform caps the digest at 128 characters.
		n, bounded := charLimit(a.Column)
		f.Empty, f.Length = true, bounded && n <= 128
	case "int_fpe":
		f.Empty = true
		switch a.Column.Type {
		case "smallint", "integer", "bigint":
			f.Length, f.CharacterKinds = true, true
		}
	case "uuid_remap":
		native := strings.EqualFold(a.Column.Type, "uuid")
		f.Empty, f.Different = true, true
		f.Length, f.CaseFolded = native, !native
	case "string_remap", shapeRemap:
		// A sample cannot rule out a later fallback. Its letters have
		// no overlap with the code permutation and can change length.
		f.Empty, f.Different = true, true
	case "email", "domain":
		// With a 64 bit keyed hash and 100 million different values, the chance
		// that any two meet is about 1 in 3,700.
		f.Empty, f.Different, f.CaseFolded = true, true, true
	case "phone", "postcode", "string_fpe":
		// Each character is replaced where it stands. Text that holds JSON can lose
		// an escape it did not need, so it can get shorter. It never gets longer.
		f.Empty, f.Length = true, true
	case "address", "city", "company", "credit_card", "date_shift", "first_name", "ip",
		"last_name", "name", "numeric_noise", "prefixed_id", "region",
		"repository", "url", "username":
		// Even an in-place transform can rewrite escaped JSON inside text.
		// Hashes and random draws can collide, even on a unique column.
		f.Empty = true
	case "nullify":
		return KeptFacts{}
	default:
		return KeptFacts{}
	}
	return f
}

// Describe only what the chosen fallback can lose.
func (a Assignment) shapeLoss() string {
	f := a.KeptFacts()
	if !f.Null {
		return " It can turn a nonempty value into NULL."
	}
	var why string
	if !f.Length {
		why += " The length can change."
	}
	if !f.CharacterKinds {
		why += " Letters and digits can change kind."
	}
	if !f.Different {
		why += " Different values can become equal."
	}
	return why
}
