package cli

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/vss96/punk-records/internal/domain"
	"github.com/vss96/punk-records/internal/embedder"
)

func TestImportSpansBatchesAndReembed(t *testing.T) {
	ctx := context.Background()
	emb := &swappableEmbedder{embedder.NewLocalHash(256)}
	app, stdout, stderr := newTestAppWithEmbedder(t, "", map[string]string{"PUNK_COMPANY": "acme"}, emb)
	run := func(stdin string, args ...string) (int, string, string) {
		stdout.Reset()
		stderr.Reset()
		app.Stdin = strings.NewReader(stdin)
		code := app.Run(ctx, args)
		return code, stdout.String(), stderr.String()
	}
	if code, _, errOut := run("company: {slug: acme, name: Acme}", "org", "apply", "-f", "-"); code != 0 {
		t.Fatal(errOut)
	}

	// One past a batch, and the last repeats a fact of the first batch.
	var facts strings.Builder
	line := func(company, content string) string {
		return fmt.Sprintf("{\"company\":%q,\"scope_type\":\"company\",\"content\":%q}\n", company, content)
	}
	for i := range domain.DefaultBatchFacts {
		facts.WriteString(line("acme", fmt.Sprintf("%x runs %x with %x", i*7919+11, i*104729+5, i*1299709+3)))
	}
	facts.WriteString(line("acme", "b runs 5 with 3"))
	code, out, errOut := run(facts.String(), "import", "-f", "-")
	if code != 0 || !strings.Contains(out, "Imported 9 fact(s): 8 stored, 1 deduplicated") {
		t.Fatalf("import: code=%d out=%q err=%q", code, out, errOut)
	}
	// A failure in the second batch is named by its place in the file.
	code, _, errOut = run(facts.String()+line("nowhere", "x"), "import", "-f", "-", "--allow-cross-company")
	if code != 1 || !strings.Contains(errOut, "fact #10: not found") {
		t.Fatalf("import with an unknown company: code=%d err=%q", code, errOut)
	}

	emb.Embedder = embedder.NewLocalHash(128)
	if code, out, errOut = run("", "reembed", "--dry-run"); code != 0 || out != "acme: 8 fact(s) to re-embed with localhash-v1-128 (128 dimensions)\n" {
		t.Fatalf("reembed --dry-run: code=%d out=%q err=%q", code, out, errOut)
	}
	// Without a company it covers every one.
	app.Getenv = func(string) string { return "" }
	if code, out, errOut = run("", "reembed"); code != 0 || out != "acme: re-embedded 8 fact(s) with localhash-v1-128 (128 dimensions)\n" {
		t.Fatalf("reembed: code=%d out=%q err=%q", code, out, errOut)
	}
	if code, out, errOut = run("", "reembed", "--json"); code != 0 || !strings.Contains(out, `"remaining": 0`) || !strings.Contains(out, `"company": "acme"`) {
		t.Fatalf("reembed --json: code=%d out=%q err=%q", code, out, errOut)
	}
}

type swappableEmbedder struct{ embedder.Embedder }

func TestImportBatchLen(t *testing.T) {
	small := make([]domain.StoreFactInput, domain.DefaultBatchFacts+1)
	if got := importBatchLen(small); got != domain.DefaultBatchFacts {
		t.Errorf("small facts: %d in a batch, want %d", got, domain.DefaultBatchFacts)
	}
	big := make([]domain.StoreFactInput, 3)
	for i := range big {
		big[i].Content = strings.Repeat("a", importBatchBytes*2/3)
	}
	if got := importBatchLen(big); got != 1 {
		t.Errorf("big facts: %d in a batch, want 1", got)
	}
	if got := importBatchLen(big[:1]); got != 1 {
		t.Errorf("one fact: %d in a batch, want 1", got)
	}
}
