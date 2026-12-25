package cli

import (
	"fmt"
	"io"
	"reflect"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/vss96/punk-records/internal/domain"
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

// printProvenance prints a line with what tells a reader how far to trust f,
// leaving out what is unknown, or no line if nothing is known.
func (a *App) printProvenance(f domain.Fact) {
	var parts []string
	add := func(key, value string) {
		if value != "" {
			parts = append(parts, key+"="+value)
		}
	}
	if !f.CreatedAt.IsZero() {
		add("created", f.CreatedAt.UTC().Format(time.DateOnly))
	}
	add("by", nameLabel(f.CreatedBy))
	add("key", nameLabel(f.CreatedByKey))
	add("agent", nameLabel(f.SourceAgent))
	if f.Confidence > 0 && f.Confidence < domain.DefaultConfidence {
		add("confidence", strconv.FormatFloat(float64(f.Confidence), 'g', -1, 32))
	}
	if f.ExpiresAt != nil {
		add("expires", f.ExpiresAt.UTC().Format("2006-01-02T15:04Z"))
	}
	if f.LastVerifiedAt != nil {
		add("verified", f.LastVerifiedAt.UTC().Format(time.DateOnly))
	}
	if n := len(f.Sources); n > 0 {
		first := sourceLabel(f.Sources[0])
		if n > 1 {
			first += fmt.Sprintf(" (+%d more)", n-1)
		}
		add("source", first)
	}
	if len(parts) > 0 {
		printText(a.Stdout, "   %s\n", strings.Join(parts, " "))
	}
}

// sourceLabel renders s as repo:path@commit with a short commit, or as its URL.
func sourceLabel(s domain.Source) string {
	if !s.IsFile() {
		return nameLabel(s.URL)
	}
	return nameLabel(s.Repo + ":" + s.Path + "@" + shortCommit(s.Commit))
}

func shortCommit(commit string) string { return commit[:min(12, len(commit))] }

// nameLabel quotes a name that could pass itself off as another field.
func nameLabel(s string) string {
	s = strings.TrimSpace(s)
	if strings.ContainsFunc(s, unicode.IsSpace) || strings.ContainsAny(s, `="`) {
		return strconv.Quote(s)
	}
	return s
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
