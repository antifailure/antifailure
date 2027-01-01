package masking

import (
	"regexp"
	"strings"
	"unicode"

	"golang.org/x/text/unicode/norm"
)

const (
	shapeSampleMinimum = 30
	// Allow one malformed code in fifty so a cast can still expose it.
	// At the minimum sample size every value must look like a code.
	maxNonCodePercent = 2
	maxAnswerPercent  = 10
)

// The prefix and separator are independently optional. Check the original
// spelling before trimming, folding case or normalizing Unicode.
const codeTail = `[-_/#]?[0-9]{1,12}([-/][0-9]{1,6})?$`

var numberedCode = regexp.MustCompile(`^([A-Z]{1,6}|[a-z]{1,6})?` + codeTail)

// NonIntegerCode reports whether a shape output proves the original had
// non-integer syntax. The fallback has no digits. Overflow is a separate fact.
func NonIntegerCode(value string) bool {
	return numberedCode.MatchString(value) && strings.Trim(strings.TrimPrefix(value, "-"), "0123456789") != ""
}

type shapeStats struct {
	rows, distinct, mostCommon, nonCodes, prefixes, rare int
	prefix                                               string
}

// Count what a reader can see, including case, width and each separator.
func codePattern(code string) string {
	pattern := []byte(code)
	for i, b := range pattern {
		switch {
		case 'a' <= b && b <= 'z':
			pattern[i] = 'a'
		case 'A' <= b && b <= 'Z':
			pattern[i] = 'A'
		case '0' <= b && b <= '9':
			pattern[i] = '0'
		}
	}
	return string(pattern)
}

func shapeCounts(values []*string) shapeStats {
	var stats shapeStats
	counts := map[string]int{}
	prefixes := map[string]bool{}
	patterns := map[string]int{}
	for _, v := range values {
		if v == nil {
			continue
		}
		word := strings.ToLower(strings.TrimSpace(*v))
		if word == "" {
			continue
		}
		stats.rows++
		counts[word]++
		stats.mostCommon = max(stats.mostCommon, counts[word])
		match := numberedCode.FindStringSubmatch(*v)
		if match == nil {
			stats.nonCodes++
			continue
		}
		stats.prefix = match[1]
		prefixes[strings.ToLower(match[1])] = true
		patterns[codePattern(*v)]++
	}
	for _, count := range patterns {
		if count < 5 {
			stats.rare += count
		}
	}
	stats.prefixes = len(prefixes)
	stats.distinct = len(counts)
	return stats
}

func fewValues(s shapeStats) bool {
	return s.distinct <= 5 || 2*s.distinct < s.rows
}

var privateWords = setOf(`health healthcare medical medicine diagnosis diagnoses diagnosed diagnostic religious religion religions faith
 pin passcode pay wage wages viral covid covid19 std orientation gay lesbian transgender abortion asylum felon felony
 bp cd4 weight bmi hba1c egfr phq9 pincode result results lgbt lgbtq refugee mental
 smoker smoking suicidal suicide geschlecht konfession familienstand
 politics political politician sex sexual sexuality gender origin origins ethnic ethnicity ethnicities criminal conviction convictions
 union unions unionized unionised income salary race races racial disability disabilities disabled marital nationality nationalities citizen citizens
 citizenship pregnant pregnancy pregnancies medication medications allergy allergies allergic blood bloodtype bloodgroup hiv genetic genetics
 biometric biometrics caste tribe tribal immigration immigrant veteran veterans
 surname firstname lastname fullname dob birth birthday birthplace street address
 symptom symptoms prescription prescriptions disease diseases dx disorder disorders treatment treatments
 condition conditions illness illnesses hivstatus hivpositive drug drugs therapy dosage vaccine vaccination
 krankheit gesundheit gehalt rezept medikament behinderung schwangerschaft
 sante maladie ordonnance medicament salaire grossesse symptome
 salud enfermedad receta medicamento sueldo embarazo sintomas
 salute malattia prescrizione farmaco stipendio gravidanza sintomi
 saude doenca prescricao remedio salario gravidez sintomas
 gezondheid ziekte recept medicijn zwangerschap symptomen`)

var personNames = setOf(`patient customer contact user employee client member person people resident
 guest staff owner sender recipient student doctor nurse subscriber buyer seller
 parent child spouse beneficiary applicant candidate author participant`)

// Long stems also cover names folded to one word by Postgres. Short
// words such as race, sex and HIV must have boundaries.
var sensitiveStems = strings.Fields(`medical health marital sexual religio ethnic diagnos disabilit pregnan viral egfr
 medicat allerg nationality surname firstname lastname fullname dateofbirth birthdate
 street address hivstatus hivpositive patientname customername contactname symptom prescription disease krankheit gesundheit malattia enfermedad salari`)

// Use the same spelling for built-in matching and the private word list.
// Keep the catalog spelling for user rules and for every database query.
func snakeName(name string) string {
	name = strings.Map(func(r rune) rune {
		if unicode.Is(unicode.Mn, r) {
			return -1
		}
		return r
	}, norm.NFD.String(name))
	letters := []rune(name)
	var b strings.Builder
	separator := false
	for i, r := range letters {
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) {
			separator = b.Len() > 0
			continue
		}
		if i > 0 && unicode.IsUpper(r) && (unicode.IsLower(letters[i-1]) || unicode.IsDigit(letters[i-1]) ||
			unicode.IsUpper(letters[i-1]) && i+1 < len(letters) && unicode.IsLower(letters[i+1])) {
			separator = true
		}
		if separator {
			b.WriteByte('_')
			separator = false
		}
		b.WriteRune(unicode.ToLower(r))
	}
	return b.String()
}

func privateTextName(name string) bool {
	normalized := snakeName(name)
	// A capital inside a word can look like a boundary, as in HbA1C.
	// Try each part alone and with those that follow it.
	parts := strings.Split(normalized, "_")
	if foldedPrivate(strings.Join(parts, ""), false) {
		return true
	}
	for i := range parts {
		joined := ""
		for _, part := range parts[i:] {
			joined += part
			if privateWords[joined] {
				return true
			}
		}
	}
	prev := ""
	// Repeated fields can have a number, as in gender2 and hiv1_status.
	words := strings.FieldsFunc(normalized, func(r rune) bool { return !unicode.IsLetter(r) })
	for _, word := range words {
		if privateWords[word] || prev == "party" && word == "affiliation" || word == "name" && personNames[prev] {
			return true
		}
		prev = word
	}
	compact := strings.Join(words, "")
	for _, stem := range sensitiveStems {
		if strings.Contains(compact, stem) {
			return true
		}
	}
	return false
}

var (
	stripSeparators    = strings.NewReplacer(" ", "", "-", "")
	internationalShape = regexp.MustCompile(`\+[1-9](?:[(). -]*[0-9]){7,14}\b`)
	cardRun            = regexp.MustCompile(`[0-9](?:[ -]?[0-9]){12,}`)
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
// destinations. Never give a skipped successor to two inputs. A missed
// value or exhausted search uses the separate letter-only mapping.
func safeShape(key []byte, in, prefix string) (string, bool) {
	if !numberedCode.MatchString(in) || unsafeShape(in) {
		return "", false
	}
	// A different prefix arriving after planning cannot join the proven cycle.
	if prefix != "" && numberedCode.FindStringSubmatch(in)[1] != prefix {
		return "", false
	}
	out := in
	for i := range remapTries {
		out = remapShape(key, out, len(prefix))
		if i > 0 && out == in {
			return "", false
		}
		if !unsafeShape(out) {
			return out, true
		}
	}
	return "", false
}
