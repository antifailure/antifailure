package verify

import (
	"cmp"
	"encoding/json"
	"hash/maphash"
	"maps"
	"regexp"
	"slices"
	"strings"
	"unicode"
)

// The detectors know a value by its form, and a name has none: "Blue Kettle" and
// "Tilda Quennel" look the same. So a column that holds original values is judged as a
// whole: by its name, by how many of its different values are written like names, and by
// how many begin with a given name that many people have.

// What a column that still holds original values looks like.
const (
	LooksPerson  = "person-name"
	LooksAddress = "street-address"
	LooksText    = "personal-text"
	// LooksUnclear is text that is not plainly harmless and not plainly personal. Like
	// LooksText it is named in the report and refuses nothing.
	LooksUnclear = "unclear"
)

const (
	isName     = iota // two to four words, each written like a name
	isWord            // one word written like a name
	isKnown           // a name that begins with a common given name
	isAddress         // a house number and a street
	isNumbered        // letters and a number, as an address has
	isProse           // a sentence
	isMention         // a sentence with somebody's name in it
	flagCount

	maxDistinct = 1 << 18
	maxFields   = 200
	// A value is taken apart to this depth and length. The rest counts as plain text.
	maxDepth  = 8
	maxInside = 1 << 16
)

// Shape is what the values of one column look like. It keeps counts and salted
// hashes, never a value.
type Shape struct {
	rows, distinct int
	perRow, perOne [flagCount]int
	seen           map[uint64][flagCount]bool
	// fields are the texts inside JSON or a list, by the key they stand at.
	fields map[string]*Shape
	// cut says that a part of a value was not taken apart.
	cut bool
	// later counts, by detector, the hits after the rows that a finding can come from.
	later map[string]int
}

var shapeSeed = maphash.MakeSeed()

// Add looks at one value.
func (s *Shape) Add(value string) { s.add(value, 0) }

func (s *Shape) add(value string, depth int) {
	value = strings.TrimSpace(value)
	if value == "" {
		return
	}
	if value[0] == '{' || value[0] == '[' {
		var doc any
		switch {
		case depth >= maxDepth || len(value) > maxInside:
			s.cut = true
		case json.Unmarshal([]byte(value), &doc) == nil:
			s.walk("", doc, depth+1)
			return
		case value[len(value)-1] == '}':
			for _, part := range listParts.FindAllString(value[1:len(value)-1], -1) {
				if part[0] == '"' {
					part = escapes.ReplaceAllString(part[1:len(part)-1], "$1")
					s.cut = s.cut || part != "" && (part[0] == '{' || part[0] == '[') && !json.Valid([]byte(part))
				}
				s.field("").add(part, depth+1)
			}
			return
		}
	}
	s.rows++
	key := maphash.String(shapeSeed, value)
	flags, old := s.seen[key]
	if !old {
		flags = look(value)
		s.distinct++
		if s.seen == nil {
			s.seen = map[uint64][flagCount]bool{}
		}
		if len(s.seen) < maxDistinct {
			s.seen[key] = flags
		}
	}
	for i, has := range flags {
		if has {
			s.perRow[i]++
			if !old {
				s.perOne[i]++
			}
		}
	}
}

var (
	listParts = regexp.MustCompile(`"(?:[^"\\]|\\.)*"|[^,{}"]+`)
	escapes   = regexp.MustCompile(`(?s)\\(.)`)
)

func (s *Shape) walk(key string, v any, depth int) {
	switch v := v.(type) {
	case string:
		s.field(key).add(v, depth)
		return
	case []any, map[string]any:
		if depth >= maxDepth {
			text, _ := json.Marshal(v)
			s.field(key).add(string(text), maxDepth) // cut there
			return
		}
	}
	switch v := v.(type) {
	case []any:
		for _, e := range v {
			s.walk(key, e, depth+1)
		}
	case map[string]any:
		for k, e := range v {
			if strings.Contains(k, " ") {
				s.field("").add(k, maxDepth) // An object can be keyed by name.
			}
			if key != "" {
				k = key + "_" + k
			}
			if len(s.fields) >= maxFields && s.fields[k] == nil {
				k = ""
			}
			s.walk(k, e, depth+1)
		}
	}
}

func (s *Shape) field(key string) *Shape {
	if s.fields == nil {
		s.fields = map[string]*Shape{}
	}
	if s.fields[key] == nil {
		s.fields[key] = &Shape{}
	}
	return s.fields[key]
}

// Judge says what a column looks like, and how many of its values made it so. It
// answers "" for a column that is plainly not about a person.
func (s *Shape) Judge(table, column string) (looks string, rows int) {
	looks, rows = s.judge(table, column)
	for key, f := range s.fields {
		in, name := column, key
		if key == "" || personColumn(table, key) {
			in, name = table, cmp.Or(key, column)
		}
		if l, n := f.Judge(in, name); rank(l) > rank(looks) || rank(l) == rank(looks) && n > rows {
			looks, rows = l, n
		}
	}
	return looks, rows
}

// partly reports that a part of a value was not looked into.
func (s *Shape) partly() bool {
	return s.cut || slices.ContainsFunc(slices.Collect(maps.Values(s.fields)), (*Shape).partly)
}

// composite matches the text of a composite value, alone or in a list, and of a
// ClickHouse list. It is not taken apart.
var composite = regexp.MustCompile(`^\(|"\(|^[\[{]'`)

var nestedType = regexp.MustCompile(`(?i)^(?:array|user-defined|tuple|map|nested)`)

func rank(looks string) int {
	return slices.Index([]string{"", LooksUnclear, LooksText, LooksAddress, LooksPerson}, looks)
}

func (s *Shape) judge(table, column string) (string, int) {
	if s.distinct == 0 {
		return "", 0
	}
	// at says whether at least one in n of the different values has the flag.
	at := func(flag, n int) bool { return s.perOne[flag] > 0 && s.perOne[flag]*n >= s.distinct }
	thing, person := thingColumn(table, column), personColumn(table, column)
	strong := func(looks string, flag int) (string, int) {
		if thing {
			looks = LooksUnclear
		} else if hasWord(column, noteWords) {
			looks = LooksText
		}
		return looks, s.perRow[flag]
	}
	few := s.distinct <= 20 && s.rows >= 5*s.distinct
	switch {
	case at(isAddress, 5):
		return strong(LooksAddress, isAddress)
	case hasWord(column, addressWords) && at(isNumbered, 2):
		return LooksAddress, s.perRow[isNumbered]
	case person && !few && s.perOne[isName]+s.perOne[isWord] >= (s.distinct+1)/2:
		return LooksPerson, s.perRow[isName] + s.perRow[isWord]
	case s.perOne[isKnown] >= 2 && at(isKnown, 10), person && at(isKnown, 3):
		return strong(LooksPerson, isKnown)
	case s.perOne[isMention] >= 2 && at(isMention, 50), hasWord(column, noteWords) && s.perOne[isMention] > 0:
		return strong(LooksText, isMention)
	case person && s.perOne[isName]+s.perOne[isWord] >= (s.distinct+1)/2:
		return LooksUnclear, s.perRow[isName] + s.perRow[isWord] // a few people on many rows
	case few || thing:
		return "", 0
	case s.perOne[isKnown] >= 2 && at(isKnown, 50):
		return LooksUnclear, s.perRow[isKnown] // some people among many other values
	case at(isProse, 5):
		return LooksUnclear, s.perRow[isProse]
	case at(isName, 2), person && at(isWord, 2):
		return LooksUnclear, s.perRow[isName] + s.perRow[isWord]
	}
	return "", 0
}

var streets = regexp.MustCompile(`\b\d{1,5}[A-Za-z]?,? (?:\p{Lu}[\p{L}\d'.-]* ){1,4}(?i:Street|St|Road|Rd|Avenue|Ave|Lane|Ln|Drive|Dr|Boulevard|Blvd|Court|Ct|Place|Pl|Terrace|Way|Close|Highway|Parkway)\b` +
	`|\p{Lu}[\p{L}.-]*(?i:stra(?:ß|ss)e|str\.|weg|platz|allee|gasse) \d{1,4}`)

func look(value string) (has [flagCount]bool) {
	has[isAddress] = len(value) <= 300 && streets.MatchString(value)
	words := strings.Fields(value)
	has[isNumbered] = len(words) > 1 && len(words) <= 12 && strings.ContainsFunc(value, unicode.IsDigit) && strings.ContainsFunc(value, unicode.IsLetter)
	if len(words) > 1 && titles[strings.ToLower(strings.TrimSuffix(words[0], "."))] {
		words = words[1:]
	}
	written, known, letters := 0, false, 0
	for i, w := range words {
		w = strings.Trim(w, `,.;:!?"'()`)
		if !onlyLetters(w) {
			continue
		}
		letters++
		capital := !unicode.IsLower([]rune(w)[0])
		if capital || nameParticles[w] {
			written++
		}
		if !givenNames[strings.ToLower(w)] || !capital && len(words) > 3 {
			continue
		}
		// "San Diego" is a place, so a name counts where a person's stands.
		known = known || i == 0 || i == len(words)-1 && strings.HasSuffix(words[0], ",")
		if i+1 < len(words) && len(words) > 4 && (i == 0 || !placeWords[words[i-1]]) {
			next := strings.Trim(words[i+1], `,.;:!?"'()`)
			has[isMention] = has[isMention] || len(next) > 1 && onlyLetters(next) && unicode.IsUpper([]rune(next)[0])
		}
	}
	switch {
	case len(words) >= 5 || len([]rune(value)) > 40 && len(words) > 1:
		has[isProse] = true
	case letters == len(words) && (written == letters || known):
		has[isWord], has[isName], has[isKnown] = letters == 1 && len(value) > 1, letters > 1, known
	}
	return has
}

func onlyLetters(w string) bool {
	return w != "" && unicode.IsLetter([]rune(w)[0]) && !strings.ContainsFunc(w, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsMark(r) && !strings.ContainsRune("'’-.", r)
	})
}

func wordSet(list string) map[string]bool {
	out := map[string]bool{}
	for _, w := range strings.Fields(list) {
		out[w] = true
	}
	return out
}

// givenNames are given names many people have, in Latin letters. Those that are also
// an everyday word, a month or a place, such as Mark, June or Florence, are left out.
var givenNames = wordSet(`aaron abdul abdullah abigail adam adriana agnes agnieszka ahmed aisha alan alberto alejandro alex alexander alexandra alfonso ali alice alicia alina alison amanda amelia amir amy ana anastasia anders
andrea andreas andrei andrew andrzej angela anita anja anna anne annette anthony antoine antonio anthea arjun arthur ashley astrid barbara beatriz benjamin bernard bernd bettina birgit björn bogdan
brandon brenda brian brigitte bruno camille carla carlos carmen carol carolina caroline catherine cecilia charles charlie christian christina christine christopher claire clara claudia claudio colin
craig cristina cynthia daniel daniela danielle david deborah deepak denise dennis derek diana diego dieter dmitri dmitry dominik donald donna dorothy douglas edith eduardo edward ekaterina elena
eleanor elisabeth elizabeth ellen elke emily emma enrique eric erik esther eva fabian fatima federico felipe fernando filip francesca francesco francisco franz françois frederick friedrich fritz
gabriel gabriela gary georg george gerald gerhard gertrud gianluca giovanni gisela giulia giuseppe gloria gonzalo grzegorz guillaume guillermo gustav hannah hans harold hassan heather heike heinrich
heinz helen helena helga henrik henry hiroshi holger hussein ibrahim ines ingrid irena irene isabel isabella ivan jacob jacqueline jakob james jamie jane janet janice jason javier jean jeffrey
jennifer jens jeremy jerzy jessica jesus jill joan joanna joao joaquin johan johann johanna johannes john jonas jonathan jorge jose josé josef joseph joshua juan judith julia julian julie jürgen
justin karen karin karl karsten katarina katarzyna katherine kathleen kathryn katja keith kelly kenneth kenji kevin khaled kimberly klaus krzysztof kumar kyle lakshmi larry lars laura lauren laurent
lea leila leon leonardo leonie linda lisa lorenzo louis louise lucas lucia luciana luis luisa lukas magdalena mahmoud malgorzata manfred manuel marcel marcin marco marcos margaret maria mariam mariana
marie mario marion marta martha martin martina mary maryam mateusz mathias matteo matthew matthias maurice megan mehmet melissa michael michal michel michelle miguel mikhail mohamed mohammad mohammed
monica monika monique mustafa nadia nancy natalia natalie nathan nicholas nicolas nicole nikolai nina noah norbert nuno olga oliver olivia omar oscar pablo pamela paolo patricia patrick paul paula
paulo pawel pedro petra peter philip philippe pierre piotr priya rachel rafael rahul rainer rajesh ralf ramon raymond rebecca renate ricardo richard rita robert roberto rodrigo roger roland ronald
rosa roxana ruth ryan sabine salma samantha samuel sandra sanjay sara sarah scott sebastian sergei sergey sergio sharon shirley silvia simon simone sofia sonia sophia sophie stefan stefania stefanie
stephanie stephen steven stuart sunita susan susanne suzanne svetlana sven sylvia takashi tamara tatiana teresa theodore theresa thomas tilda timothy tobias tomasz torsten tyler ulrich ulrike ursula
uwe valentina vanessa vera veronica vijay viktor vincent vladimir walter wei wendy werner wilhelm william wolfgang xavier yasmin yolanda youssef yuki yusuf yvonne zoe`)

var (
	placeWords    = wordSet("San Santa St St. Saint Lake Mount Port Fort New")
	titles        = wordSet("mr mrs ms miss mx dr prof sir herr frau mme mlle sr sra")
	nameParticles = wordSet("van von de del della der den di da dos du la le el al bin y")
)

// Words in the name of a table or a column, in the singular.
var (
	personWords = wordSet(`user customer client patient employee member person people contact guest student teacher driver candidate lead subscriber staff owner sender receiver recipient
payer buyer seller passenger doctor nurse visitor applicant profile attendee participant author creator reporter reviewer parent guardian beneficiary assignee holder cardholder signatory spouse tenant resident donor volunteer agent manager`)
	// ownNames are columns that hold a person's name wherever they stand.
	ownNames     = wordSet("firstname lastname fullname surname givenname familyname middlename nickname forename maidenname vorname nachname prenom prénom apellido cognome")
	nameWords    = wordSet("name nom nombre nome")
	addressWords = wordSet("address street addr adresse strasse")
	noteWords    = wordSet("note message comment feedback bio biography remark complaint transcript memo reply letter summary description body content text history reason")
	// thingWords are what is not a person, though its names can look like one's.
	thingWords = wordSet(`product item sku plan category tag type group role permission status state country currency language locale feature setting config template project event repository document page
brand department team organization company service version job queue channel color size unit tax rate menu article post blog book song album file artist movie film game recipe course location place city region
station venue store branch vendor supplier manufacturer model material theme icon help kind level priority stage format method title`)
)

var nameParts = regexp.MustCompile(`\p{Lu}+\p{Ll}*|\p{Ll}+`)

// partsOf splits a name into its words, in lower case.
func partsOf(name string) []string {
	parts := nameParts.FindAllString(name, -1)
	for i, p := range parts {
		parts[i] = strings.ToLower(p)
	}
	return parts
}

// in reports a word that is in a set of words in the singular.
func in(set map[string]bool, w string) bool {
	return set[w] || set[strings.TrimSuffix(w, "s")] || set[strings.TrimSuffix(w, "es")] || strings.HasSuffix(w, "ies") && set[strings.TrimSuffix(w, "ies")+"y"]
}

func hasWord(name string, set map[string]bool) bool {
	return slices.ContainsFunc(partsOf(name), func(w string) bool { return in(set, w) })
}

// lastWord is what a name is about: a user_group is a group.
func lastWord(name string) string {
	if p := partsOf(name); len(p) > 0 {
		return p[len(p)-1]
	}
	return ""
}

func personColumn(table, column string) bool {
	parts, last := partsOf(column), lastWord(column)
	joined := strings.Join(parts, "")
	switch {
	case hasWord(column, addressWords):
		return false
	case in(personWords, last), slices.ContainsFunc(slices.Collect(maps.Keys(ownNames)), func(own string) bool { return strings.HasSuffix(joined, own) }):
		return true
	case !nameWords[last]:
		return false
	case len(parts) > 1 && in(personWords, parts[len(parts)-2]):
		return true
	}
	return !thingColumn("", column) && in(personWords, lastWord(table))
}

// thingColumn reports a column that names a thing.
func thingColumn(table, column string) bool {
	switch {
	case in(thingWords, lastWord(column)):
		return true
	case hasWord(column, personWords):
		return false
	}
	return hasWord(column, thingWords) || in(thingWords, lastWord(table))
}
