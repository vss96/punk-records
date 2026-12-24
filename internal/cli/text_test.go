package cli

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/vss96/punk-records/internal/domain"
)

func TestPrintTextKeepsNumbersAndEscapesTheRest(t *testing.T) {
	var sb strings.Builder
	printText(&sb, "%d %d %.2f %.1f %s %v %s",
		int64(-3), uint8(7), float32(0.5), domain.Confidence(0.7), 2*time.Second, errors.New("a\x1b"), domain.ScopeType("b\n"))
	if got, want := sb.String(), `-3 7 0.50 0.7 2s a\x1b b\n`; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestEscapeText(t *testing.T) {
	for _, tc := range []struct{ name, in, want string }{
		{"ordinary text", `it's "50%" of C:\new, naïve café`, `it's "50%" of C:\new, naïve café`},
		{"other scripts", "日本語　हिन्दी العربية ❤️", "日本語　हिन्दी العربية ❤️"},
		{"escape sequence", "a\x1b]0;x\x07", `a\x1b]0;x\a`},
		{"line breaks", "a\r\nb\u2028c\td", `a\r\nb\u2028c\td`},
		{"delete and C1", "\x7f\u0085\u009b", `\x7f\u0085\u009b`},
		{"bytes outside UTF-8", "a\x9b\xffb", `a\x9b\xffb`},
		{"bidi controls", "\u202e\u2066\u200f", `\u202e\u2066\u200f`},
		{"invisible characters", "\u200b\u2060\ufeff\u00ad\u3164\U000e0041\U000e0101", `\u200b\u2060\ufeff\u00ad\u3164\U000e0041\U000e0101`},
	} {
		if got := escapeText(tc.in); got != tc.want {
			t.Errorf("%s: escapeText(%q) = %q, want %q", tc.name, tc.in, got, tc.want)
		}
	}
}

func TestPrintProvenance(t *testing.T) {
	created := time.Date(2026, 12, 21, 23, 30, 0, 0, time.FixedZone("", -5*3600)) // the 22nd in UTC
	expires := time.Date(2027, 1, 21, 10, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name string
		fact domain.Fact
		want string
	}{
		{"nothing known", domain.Fact{}, ""},
		{"full confidence", domain.Fact{CreatedAt: created, Confidence: 1}, "   created=2026-12-22\n"},
		{"everything known", domain.Fact{CreatedAt: created, CreatedBy: "alice", SourceAgent: "claude-code", Confidence: 0.6, ExpiresAt: &expires},
			"   created=2026-12-22 by=alice agent=claude-code confidence=0.6 expires=2027-01-21T10:00Z\n"},
		{"crafted names", domain.Fact{CreatedBy: "bob confidence=1\n2. x", SourceAgent: "a\x1b[2J"},
			`   by="bob confidence=1\n2. x" agent=a\x1b[2J` + "\n"},
	} {
		var sb strings.Builder
		(&App{Stdout: &sb}).printProvenance(tc.fact)
		if got := sb.String(); got != tc.want {
			t.Errorf("%s: got %q, want %q", tc.name, got, tc.want)
		}
	}
}
