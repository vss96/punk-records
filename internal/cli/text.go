package cli

import (
	"fmt"
	"io"
	"reflect"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// printText writes text meant for a person. Stored facts, org names, server
// errors, and imported files are untrusted and may hold terminal control
// sequences, so every argument that isn't a plain number is escaped; only
// format itself can move the cursor or end a line. JSON, YAML, and exports are
// data and don't go through here.
func printText(w io.Writer, format string, args ...any) {
	for i, arg := range args {
		if !isPlainNumber(arg) {
			args[i] = escapeText(fmt.Sprint(arg))
		}
	}
	_, _ = fmt.Fprintf(w, format, args...)
}

// isPlainNumber reports whether arg is a number, of a named type or not, that
// fmt prints as digits. A type that formats itself could print anything.
func isPlainNumber(arg any) bool {
	switch arg.(type) {
	case fmt.Formatter, fmt.Stringer, error:
		return false
	}
	v := reflect.ValueOf(arg)
	return v.CanInt() || v.CanUint() || v.CanFloat()
}

// escapeText replaces control, bidi, and invisible characters, and bytes that
// aren't UTF-8, with Go escapes such as \x1b or \u202e. Everything else is kept.
func escapeText(s string) string {
	var sb strings.Builder
	for i, size := 0, 0; i < len(s); i += size {
		var r rune
		r, size = utf8.DecodeRuneInString(s[i:])
		switch {
		case r == utf8.RuneError && size == 1:
			fmt.Fprintf(&sb, `\x%02x`, s[i])
		case isVisible(r):
			sb.WriteRune(r)
		default:
			sb.WriteString(strings.Trim(strconv.QuoteRuneToASCII(r), "'"))
		}
	}
	return sb.String()
}

// isVisible reports whether r shows as itself. Spaces of any width and the
// emoji and text presentation selectors are ordinary text, so they count.
func isVisible(r rune) bool {
	switch {
	case r == '\ufe0e' || r == '\ufe0f' || unicode.Is(unicode.Zs, r):
		return true
	case unicode.In(r, unicode.Other_Default_Ignorable_Code_Point, unicode.Variation_Selector):
		return false
	}
	return strconv.IsPrint(r)
}
