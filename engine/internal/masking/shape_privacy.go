package masking

import (
	"errors"
	"regexp"
	"strings"
	"unicode"
)

// Require at least one page sample worth of usable rows. A list of five
// choices was already too small. On larger samples also count repeats.
const shapeSampleMinimum = 8

func shapeCounts(values []*string) (rows, distinct int) {
	seen := map[string]bool{}
	for _, v := range values {
		if v == nil {
			continue
		}
		word := strings.ToLower(strings.TrimSpace(*v))
		if word == "" {
			continue
		}
		rows++
		seen[word] = true
	}
	return rows, len(seen)
}

func fewValues(rows, distinct int) bool {
	return distinct <= 5 || 2*distinct < rows
}

var privateWords = setOf(`health healthcare medical medicine diagnosis diagnoses diagnosed diagnostic religious religion religions faith
 politics political politician sex sexual sexuality gender origin origins ethnic ethnicity ethnicities criminal conviction convictions
 union unions unionized unionised income salary race races racial disability disabilities disabled marital nationality nationalities citizen citizens
 citizenship pregnant pregnancy pregnancies medication medications allergy allergies allergic blood hiv genetic genetics
 biometric biometrics caste tribe tribal immigration immigrant veteran veterans`)

// Match whole words, including the boundaries in patientHIVStatus.
func privateTextName(name string) bool {
	letters := []rune(name)
	start := 0
	prev := ""
	for i := 0; i <= len(letters); i++ {
		end := i == len(letters) || !unicode.IsLetter(letters[i])
		if !end {
			startsWord := i > start && unicode.IsUpper(letters[i]) &&
				(unicode.IsLower(letters[i-1]) || i+1 < len(letters) && unicode.IsLower(letters[i+1]))
			if !startsWord {
				continue
			}
		}
		if i > start {
			word := strings.ToLower(string(letters[start:i]))
			if privateWords[word] || prev == "party" && word == "affiliation" {
				return true
			}
			prev = word
		}
		start = i
		if end {
			start++
		}
	}
	return false
}

var (
	stripSeparators    = strings.NewReplacer(" ", "", "-", "")
	internationalShape = regexp.MustCompile(`\+[1-9](?:[(). -]*[0-9]){7,14}\b`)
	cardRun            = regexp.MustCompile(`[0-9](?:[ -]?[0-9]){12,}`)
	errUnsafeShape     = errors.New("masking: no safe replacement with this shape. Empty the column or give it a rule that hides the format")
)

// The verifier exempts test card prefixes and needs a hint for a
// national phone number. Neither exemption is safe for a random draw.
func unsafeShape(s string) bool {
	if strings.Contains(s, "@") || nationalNumber.MatchString(s) || internationalShape.MatchString(s) || looksReal(s) {
		return true
	}
	for _, run := range cardRun.FindAllString(s, -1) {
		digits := stripSeparators.Replace(run)
		if len(digits) <= 19 && luhnCheckDigit(digits[:len(digits)-1]) == int(digits[len(digits)-1]-'0') {
			return true
		}
	}
	return false
}

// On each permutation cycle, delete unsafe entries as both sources and
// destinations. Each remaining entry has exactly one predecessor. A cap
// can refuse a value but never gives its successor to a second input.
func safeShape(key []byte, in string) (*string, error) {
	if unsafeShape(in) {
		return nil, errUnsafeShape
	}
	out := in
	for i := range remapTries {
		out = remapShape(key, out)
		if i > 0 && out == in {
			return nil, errUnsafeShape
		}
		if !unsafeShape(out) {
			return str(out), nil
		}
	}
	return nil, errUnsafeShape
}
