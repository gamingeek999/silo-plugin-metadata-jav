package main

import (
	"regexp"
	"strings"
)

// Code is a JAV product code such as MIDA-533. Shop is the numeric shop prefix
// some files carry (the 476 of 476MLA-276), which the databases leave out.
type Code struct {
	Shop   string
	Label  string
	Number string
}

const fc2Label = "FC2-PPV"

func (c Code) isFC2() bool { return c.Label == fc2Label }

func (c Code) String() string { return c.Label + "-" + c.Number }

var (
	taggedCodeRE = regexp.MustCompile(`(?i)#\s*(\d{0,3})([a-z]{2,8})[-_ ](\d{2,5})(?:[^0-9a-z]|$)`)
	dashCodeRE   = regexp.MustCompile(`(?i)(?:^|[^0-9a-z])(\d{0,3})([a-z]{2,8})[-_](\d{2,5})(?:[^0-9]|$)`)
	fc2RE        = regexp.MustCompile(`(?i)(?:^|[^0-9a-z])fc2[-_ ]*(?:ppv)?[-_ ]*(\d{5,8})(?:[^0-9]|$)`)
	bareCodeRE   = regexp.MustCompile(`(?i)^\s*(\d{0,3})([a-z]{2,8}) ?(\d{3,5})\s*$`)
)

// notLabels are words that sit before a number in ordinary release names.
var notLabels = map[string]bool{
	"PART": true, "VOL": true, "DISC": true, "DISK": true, "CD": true, "DVD": true,
	"EP": true, "EPISODE": true, "SCENE": true, "PPV": true, "MP": true, "HEVC": true,
	"AVC": true, "AAC": true, "FPS": true,
}

// ExtractCode finds the product code in a filename or search text. A code
// after "#" wins, then a dashed one, then text that is only a code ("mida533").
// FC2 articles have their own number, which no other code can be mistaken for.
func ExtractCode(text string) (Code, bool) {
	if m := fc2RE.FindStringSubmatch(text); m != nil {
		return newCode("", fc2Label, m[1])
	}
	for _, re := range []*regexp.Regexp{taggedCodeRE, dashCodeRE, bareCodeRE} {
		for _, m := range re.FindAllStringSubmatch(text, -1) {
			if c, ok := newCode(m[1], m[2], m[3]); ok {
				return c, true
			}
		}
	}
	return Code{}, false
}

func newCode(shop, label, number string) (Code, bool) {
	label = strings.ToUpper(label)
	if notLabels[label] {
		return Code{}, false
	}
	// Databases pad to three digits: "mida00533" and "MIDA-533" are one code.
	number = strings.TrimLeft(number, "0")
	if number == "" {
		return Code{}, false
	}
	for len(number) < 3 {
		number = "0" + number
	}
	return Code{Shop: shop, Label: label, Number: number}, true
}

// sameCode compares a code a site reports with the one that was asked for, so
// a fuzzy site search can never supply a neighboring title.
func sameCode(site string, want Code) bool {
	got, ok := ExtractCode(site)
	return ok && got.Label == want.Label && got.Number == want.Number
}

var hepburn = strings.NewReplacer(
	"sya", "sha", "syu", "shu", "syo", "sho", "tya", "cha", "tyu", "chu", "tyo", "cho",
	"zya", "ja", "zyu", "ju", "zyo", "jo", "shi", "shi", "chi", "chi", "tsu", "tsu",
	"si", "shi", "ti", "chi", "tu", "tsu", "zi", "ji", "sha", "sha", "shu", "shu", "sho", "sho",
	"cha", "cha", "chu", "chu", "cho", "cho", "hu", "fu",
)

// romanName turns the sites' "Isikawa mio" (family name first, Kunrei
// spelling) into the usual English form "Mio Ishikawa".
func romanName(s string) string {
	words := strings.Fields(strings.ToLower(strings.ReplaceAll(s, "_", " ")))
	for i, w := range words {
		w = hepburn.Replace(w)
		words[i] = strings.ToUpper(w[:1]) + w[1:]
	}
	if len(words) == 2 {
		words[0], words[1] = words[1], words[0]
	}
	return strings.Join(words, " ")
}
