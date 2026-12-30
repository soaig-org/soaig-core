package password

import (
	"slices"
	"strings"
	"unicode/utf8"
)

// minUnpredictable is how many characters must be left without what everybody tries first.
const minUnpredictable = 8

// minPersonal is the length from which a name of the user counts. A shorter one is in many words.
const minPersonal = 3

// common holds what most guessed passwords are made of, in English and in French, and the rows
// of the keyboards. A word that contains another one comes first.
var common = []string{
	"administrateur", "administrator", "motdepasse", "bienvenue", "passphrase", "password", "passwd", "changeme", "changezmoi",
	"letmein", "welcome", "default", "secret", "iloveyou", "jetaime", "sunshine", "princess", "football", "baseball",
	"dragon", "monkey", "soleil", "bonjour", "azertyuiop", "qsdfghjklm", "wxcvbn", "qwertyuiop", "asdfghjkl", "zxcvbnm",
	"qwertz", "azerty", "qwerty", "admin", "gateway", "soaig", "root", "user", "test",
}

// disguises are the characters that people write in place of a letter.
var disguises = map[rune]rune{'@': 'a', '4': 'a', '3': 'e', '1': 'i', '!': 'i', '0': 'o', '$': 's', '5': 's', '7': 't'}

// Guessable tells whether a password is mostly made of common words, of the names of its user,
// of sequences such as 1234 and of repetitions.
func Guessable(password string, names ...string) bool {
	left := []rune(strings.ToLower(password))
	for _, word := range slices.Concat(personal(names), common) {
		left = without(left, []rune(word))
	}
	return unpredictable(left) < minUnpredictable
}

func personal(names []string) []string {
	var words []string
	for _, name := range names {
		for _, word := range strings.FieldsFunc(strings.ToLower(name), func(r rune) bool { return strings.ContainsRune("@.-_ ", r) }) {
			if utf8.RuneCountInString(word) >= minPersonal {
				words = append(words, word)
			}
		}
	}
	return words
}

// without replaces each copy of a word by one character that counts for nothing.
func without(text, word []rune) []rune {
	var left []rune
	for len(text) > 0 {
		if startsWith(text, word) {
			left, text = append(left, 0), text[len(word):]
			continue
		}
		left, text = append(left, text[0]), text[1:]
	}
	return left
}

func startsWith(text, word []rune) bool {
	return len(text) >= len(word) && slices.EqualFunc(text[:len(word)], word, func(written, meant rune) bool {
		return written == meant || disguises[written] == meant
	})
}

// unpredictable counts the characters that neither follow the previous one, as in 1234, nor
// repeat what is before them, as in abcabc.
func unpredictable(text []rune) int {
	count := 0
	for i, r := range text {
		if r == 0 || i > 0 && follows(text[i-1], r) || repeats(text, i) {
			continue
		}
		count++
	}
	return count
}

func follows(previous, r rune) bool {
	return r-previous <= 1 && previous-r <= 1
}

// repeats tells whether the three characters that end at i were already written.
func repeats(text []rune, i int) bool {
	const length = 3
	if i < length {
		return false
	}
	end := text[i-length+1 : i+1]
	for start := range i - length + 1 {
		if slices.Equal(text[start:start+length], end) {
			return true
		}
	}
	return false
}
