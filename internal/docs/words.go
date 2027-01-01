package docs

import (
	"iter"
	"strings"
	"unicode"
)

// common has the words that say nothing about what a text is about, without their endings, and what
// is left of their short forms, such as what's and doesn't. They count nowhere.
var common = func() map[string]bool {
	stems := map[string]bool{}
	for word := range strings.FieldsSeq(`a an and are as at be but by can could did do does for
		from get got had has have how i if in into is it its make me my need of on or our should
		so that the their them then there these this to use used using want was we what when where
		which who why will with would you your
		s t re ll ve d m aren couldn didn doesn don hadn hasn haven isn shouldn wasn won wouldn`) {
		stems[withoutEnding(word)] = true
	}
	return stems
}()

// languages has the names of languages that would be cut into other words, and what the code
// samples of the docs call them. A small c has to follow a space, as doc#editor is a relation.
var languages = [][2]string{
	{"C#", " csharp "},
	{" c#", " csharp "},
	{"C++", " cpp "},
	{" c++", " cpp "},
	{"JavaScript", "javascript"},
}

// words returns the words of Markdown in the form in which they are compared: in lower case,
// without simple endings and without the common words. A name in camel case or snake case counts
// whole and by its parts. The address of a link does not count.
func words(markdown string) iter.Seq[string] {
	markdown = " " + markdown
	for _, language := range languages {
		markdown = strings.ReplaceAll(markdown, language[0], language[1])
	}
	return func(yield func(string) bool) {
		// The names of one word go into the same slice again and again, as a text has many words.
		var names []string
		for text := range withoutAddresses(markdown) {
			for name := range strings.FieldsFuncSeq(text, isBetweenWords) {
				names = appendNames(names[:0], strings.Trim(name, "_"))
				for _, word := range names {
					word = withoutEnding(strings.ToLower(word))
					if word != "" && !common[word] && !yield(word) {
						return
					}
				}
			}
		}
	}
}

// withoutAddresses returns the pieces of Markdown between the addresses of its links.
func withoutAddresses(markdown string) iter.Seq[string] {
	return func(yield func(string) bool) {
		for {
			text, after, isLink := strings.Cut(markdown, "](")
			if !yield(text) || !isLink {
				return
			}
			markdown = after[addressLen(after):]
		}
	}
}

// addressLen returns the length of the address at the start of text, which ends before the
// parenthesis that closes the link. It is 0 when none does on the same line: that is no link.
func addressLen(text string) int {
	open := 1
	for i := range len(text) {
		switch text[i] {
		case '(':
			open++
		case ')':
			open--
		case '\n':
			return 0
		}
		if open == 0 {
			return i
		}
	}
	return 0
}

func isBetweenWords(r rune) bool {
	return r != '_' && !unicode.IsLetter(r) && !unicode.IsDigit(r) && !unicode.IsMark(r)
}

// appendNames appends a name and, when it has several parts, each of them: checkAllTenants, check,
// All and Tenants. Capitals stay together, as in PDPUrl: PDP and Url.
func appendNames(names []string, name string) []string {
	names = append(names, name)
	start := 0
	for i := 1; i < len(name); i++ {
		if name[i] != '_' && !startsPart(name, i) {
			continue
		}
		names = append(names, name[start:i])
		if start = i; name[i] == '_' {
			start++
		}
	}
	if start > 0 {
		names = append(names, name[start:])
	}
	return names
}

// startsPart says whether the capital at i, which is not the first letter, begins a part of a name
// in camel case. The last one of several does when at least two small letters follow, so APIs is
// one word. Only the letters a to z have parts, so no other letter is cut in two.
func startsPart(name string, i int) bool {
	if !isCapital(name[i]) {
		return false
	}
	return !isCapital(name[i-1]) || i+2 < len(name) && isSmall(name[i+1]) && isSmall(name[i+2])
}

func isCapital(b byte) bool { return 'A' <= b && b <= 'Z' }

func isSmall(b byte) bool { return 'a' <= b && b <= 'z' }

// withoutEnding cuts the ending of a plural, and then -ing, -ed or a last e, off a word in lower
// case. So create, creates, creating and created are the same. What is left need not be a word, as
// it is only compared with others that were cut the same way. Of the words with three letters only
// ids loses its s, as most others that end in one are no plurals, such as aws.
func withoutEnding(word string) string {
	switch {
	case word == "ids":
		return "id"
	case len(word) > 4 && strings.HasSuffix(word, "ies"):
		word = word[:len(word)-3] + "y"
	case len(word) > 3 && strings.HasSuffix(word, "s") && !strings.HasSuffix(word, "ss"):
		word = word[:len(word)-1]
	}
	switch {
	case len(word) > 5 && strings.HasSuffix(word, "ing"):
		return word[:len(word)-3]
	case len(word) > 4 && strings.HasSuffix(word, "ed"):
		return word[:len(word)-2]
	case len(word) > 3 && strings.HasSuffix(word, "e"):
		return word[:len(word)-1]
	}
	return word
}
