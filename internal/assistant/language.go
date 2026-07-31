package assistant

import (
	"fmt"
	"unicode"
)

// Answering in the shopkeeper's language turned out to need saying out loud.
//
// Asked a question in Burmese, Gemma 4 E2B replied in Sinhala — two low-resource
// scripts a 2B model evidently conflates. It was not guessing wildly; it was
// trying to match the language of the question and getting the script wrong.
// Naming the language and its script in the system prompt fixes it, and the
// check below is the net for when it does not: an answer full of a script the
// shopkeeper cannot read, carrying their own takings, is worse than no answer.

// Language tells the model what to write, and this package what to expect back.
type Language struct {
	Locale string // "en", "my"
	Name   string // in English, for the instruction
	Native string // as its own speakers write it
	Script string // named in the instruction, so the model cannot substitute a cousin
	// InScript reports whether a letter belongs to this language's script.
	InScript func(rune) bool
}

var languages = map[string]Language{
	"en": {
		Locale: "en", Name: "English", Native: "English", Script: "Latin",
		InScript: func(r rune) bool { return r < 0x0250 },
	},
	"my": {
		Locale: "my", Name: "Burmese", Native: "မြန်မာဘာသာ", Script: "Myanmar",
		InScript: func(r rune) bool { return r >= 0x1000 && r <= 0x109F },
	},
}

// LanguageFor returns the language to answer in, defaulting to English.
func LanguageFor(locale string) Language {
	if l, ok := languages[locale]; ok {
		return l
	}
	return languages["en"]
}

// styleRules is the language and formatting paragraph of the system prompt.
//
// It names the wrong scripts explicitly. "Answer in Burmese" alone left the
// model free to reach for a neighbour; listing what not to use did not.
//
// It sits in the middle of the prompt rather than at the end. Appended last it
// crowded out tool calling — see the note on systemPromptFor.
func (l Language) styleRules() string {
	if l.Locale == "en" {
		return "Write in English. Plain sentences, no markdown. Repeat every amount " +
			"exactly as a tool gave it, with its currency symbol."
	}
	return fmt.Sprintf(
		"Write in %s (%s), %s script only — never Sinhala, Thai, Khmer or Devanagari. "+
			"Plain sentences, no markdown. Repeat every amount exactly as a tool gave it, "+
			"in Latin digits with its currency symbol: do not convert the numerals and do "+
			"not translate the symbol.",
		l.Name, l.Native, l.Script)
}

// wrongScript reports whether an answer is mostly in a script the reader cannot
// be expected to read.
//
// It is deliberately forgiving. Product names, SKUs and amounts are Latin in
// every language this app ships, so Latin never counts against an answer; only
// a third script does. The threshold is high enough that a stray borrowed word
// passes and a whole answer in the wrong alphabet does not.
func (l Language) wrongScript(answer string) bool {
	var expected, foreign int
	for _, r := range answer {
		if !unicode.IsLetter(r) {
			continue
		}
		switch {
		case r < 0x0250: // Latin, and the punctuation that travels with it
			continue
		case l.InScript(r):
			expected++
		default:
			foreign++
		}
	}
	if foreign == 0 {
		return false
	}
	// A handful of foreign letters in an otherwise fine answer is not worth
	// throwing away; a majority of them means the model changed language.
	return foreign > expected
}

// WrongScript is exported for the agent, which retries once before giving up.
func (l Language) WrongScript(answer string) bool { return l.wrongScript(answer) }
