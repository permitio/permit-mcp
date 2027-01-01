package logging

import "unicode"

// Unseen reports whether a person who reads a text would not see a letter or could not tell it from
// a space, or whether the letter changes how the rest is read, such as its direction.
func Unseen(letter rune) bool {
	return !unicode.IsPrint(letter) ||
		unicode.Is(unicode.Other_Default_Ignorable_Code_Point, letter) ||
		unicode.Is(unicode.Variation_Selector, letter)
}
