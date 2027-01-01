package masking

import (
	"strings"
	"unicode"
)

// phone, string_fpe and postcode rewrite a value in place. They used to know the
// digits and the letters a to z and let everything else stand, so a name written in
// Cyrillic or Chinese, and any name in a phone column, stayed whole in the copy
// while its rule said the column was replaced.

// letterSet is what a letter may become.
type letterSet []rune

func span(first, last rune) letterSet {
	out := make(letterSet, 0, last-first+1)
	for r := first; r <= last; r++ {
		out = append(out, r)
	}
	return out
}

var latinSmall = span('a', 'z')

// The older East Asian encodings hold a few thousand characters each, and a server
// refuses to store any other in such a column, which stops the refresh. These common
// ones are in all of them: GB2312, Big5, Shift JIS, EUC-JP and EUC-KR for hanSet, and
// EUC-KR for hangulSet.
const (
	hanSet = "一二三四五六七八九十百千天地日月星光明山川水火木金土石田林花草竹米豆果菜春夏秋冬西南北中央上下左右前後高大小短方正直平安" +
		"和同心手足目耳口面身人子女男父母兄弟妹友先生年少老白赤色玉衣食住行走立坐言文字本歌音家屋室城市町村里道路牛羊犬雨雪海洋河" +
		"江湖池泉岩谷野原森根枝苗松梅桃李朝夕夜今昔早分秒半多全部名新古元始出入去回加算量度重弱寒冷深近外表向交通信工作用具刀力弓" +
		"矢布皮毛角羽仁智忠孝福吉永久成功利益主客王公民世界代士官位任令命理由意思想念感情志希望自然物事件所形式法例格的品性能技科" +
		"校育英美都府丁番州岸港沿波浪潮流沙漠空宇宙太"
	hangulSet = "가각간갈감강개거건걸검게겨격견결경계고곡곤공과관광교구국군궁권귀규균그극근금급기길김나낙난날남내너넓년노녹논농높누눈늘능" +
		"니다단달담답당대더덕도독돈동두둘드득들등디따라락란람랑래량려력련렬령로록론료루류륙률리린림마막만말망매맥맹면명모목몽묘무" +
		"묵문물미민밀바박반발방배백번벌범법벽변별병보복본봉부북분불비빈빛사산살삼상새색생서석선설섬성세소속손송수숙순술숨승시식신" +
		"실심아악안알암양어언얼업여역연열영예오옥온완왕외요용우운울웅원월위유육윤율은음의이익인일임입자작잔장재저적전절점정제조족" +
		"존종좌주죽준중즉지직진질집차찬참창채책처천철청체초촌총최추축춘출충취측치친칠침카코타탁탄태토통특파판팔편평포표품풍피필하" +
		"학한할함합해행향허헌혁현혈형혜호혼홍화환활황회효후훈휘희"
)

// alphabets says what a letter of each script becomes: another one of the same
// script and case, so a CHECK that names the script still holds. A Latin letter with
// an accent becomes a plain one, which every such CHECK and every encoding accepts.
var alphabets = []struct {
	script         *unicode.RangeTable
	small, capital letterSet
}{
	{unicode.Latin, latinSmall, span('A', 'Z')},
	{unicode.Cyrillic, span(0x430, 0x44F), span(0x410, 0x42F)},
	{unicode.Greek, span(0x3B1, 0x3C1), span(0x391, 0x3A1)},
	{unicode.Hebrew, span(0x5D0, 0x5EA), nil},
	{unicode.Arabic, span(0x628, 0x63A), nil},
	{unicode.Devanagari, span(0x915, 0x939), nil},
	{unicode.Thai, span(0xE01, 0xE2E), nil},
	{unicode.Hiragana, span(0x3041, 0x3093), nil},
	{unicode.Katakana, span(0x30A1, 0x30F6), nil},
	{unicode.Hangul, letterSet(hangulSet), nil},
	{unicode.Han, letterSet(hanSet), nil},
}

// otherLetter draws the replacement of a letter. A space, a punctuation mark or a
// symbol stays. last is what the letter before it was drawn from, and it is returned
// for the next one: an accent that is a character of its own belongs to no script and
// follows the letter it stands on.
func otherLetter(s *prfStream, r rune, last letterSet) (rune, letterSet) {
	if !unicode.IsLetter(r) && !unicode.IsNumber(r) && !unicode.IsMark(r) {
		return r, last
	}
	b := last
	for _, a := range alphabets {
		if unicode.Is(a.script, r) {
			b = a.small
			if unicode.IsUpper(r) && a.capital != nil {
				b = a.capital
			}
			break
		}
	}
	return b[s.intn(len(b))], b
}

// phoneWords are the words that say what a number is, or that there is none. They
// stay: an application reads them, and a CHECK may ask for them. The list is closed,
// because any other word beside a number can be a name.
var phoneWords = map[string]bool{
	"ext": true, "extn": true, "extension": true, "x": true,
	"tel": true, "sms": true, "whatsapp": true,
	"fax": true, "mobile": true, "sip": true, "rcs": true, "client": true, "messenger": true,
	"unknown": true, "anonymous": true,
}

// phoneLetters marks the letters of a phone number that are replaced: all but those
// of phoneWords.
func phoneLetters(runes []rune) []bool {
	out := make([]bool, len(runes))
	part := func(r rune) bool {
		return !unicode.IsDigit(r) && (unicode.IsLetter(r) || unicode.IsNumber(r) || unicode.IsMark(r))
	}
	for i := 0; i < len(runes); {
		end := i
		for end < len(runes) && part(runes[end]) {
			end++
		}
		if end == i {
			i++
			continue
		}
		replace := !phoneWords[strings.ToLower(string(runes[i:end]))]
		for ; i < end; i++ {
			out[i] = replace
		}
	}
	return out
}
