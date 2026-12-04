package core

import (
	"math/rand"
	"reflect"
	"strings"
	"testing"
	"unsafe"

	"github.com/vale-cli/vale/v3/internal/nlp"
)

// TestLiveMasksPlaceAsCopiesDo holds a file whose context is written to
// against one that copies its context for every mask: the same alerts, in
// the same places, whatever the page and the matches.
func TestLiveMasksPlaceAsCopiesDo(t *testing.T) {
	rng := rand.New(rand.NewSource(7)) //nolint:gosec // a fixed seed, so a failure repeats
	words := []string{
		"the", "the", "a", "word", "wörd", "#12", "`code`", "it's", "“quoted”",
		"well-known", "_em_", "and", "and", "$x$", "thé", "#", "@you", "end.",
	}
	for round := 0; round < 60; round++ {
		var page strings.Builder
		var lines []string
		for page.Len() < 6000 {
			n := 1 + rng.Intn(9)
			parts := make([]string, n)
			for i := range parts {
				parts[i] = words[rng.Intn(len(words))]
			}
			line := strings.Repeat(" ", rng.Intn(3)) + strings.Join(parts, " ")
			lines = append(lines, line)
			page.WriteString(line + "\n")
			if rng.Intn(4) == 0 {
				lines = append(lines, "")
				page.WriteString("\n")
			}
		}
		content := page.String()

		run := func(live bool) []Alert {
			f := &File{ChkToCtx: map[string]string{}, history: map[string]int{}, limits: map[string]int{}, Format: "markup"}
			f.SetText(content)
			ctx := content
			if live {
				buf := []byte(content)
				f.SetLiveContext(buf)
				ctx = unsafe.String(unsafe.SliceData(buf), len(buf))
			}
			seq := rand.New(rand.NewSource(int64(round))) //nolint:gosec // a fixed seed, so a failure repeats
			offset := 0
			for n, line := range lines {
				at := offset
				offset += len(line) + 1
				if strings.TrimSpace(line) == "" {
					continue
				}
				// A block's text is its line, less the markup a walker drops.
				text := strings.NewReplacer("`", "", "_", "").Replace(strings.TrimSpace(line))
				blk := nlp.NewLinedBlock(ctx, text, "text.md", n)
				blk.Offset = at + len(line) - len(strings.TrimLeft(line, " "))
				if seq.Intn(3) == 0 {
					blk.Offset = -1
				}
				f.StartBlock()
				for range 1 + seq.Intn(6) {
					fields := strings.Fields(text)
					i := seq.Intn(len(fields))
					match := fields[i]
					if j := i + 1 + seq.Intn(2); j <= len(fields) {
						match = strings.Join(fields[i:j], " ")
					}
					begin := strings.Index(text, match)
					check := []string{"A", "B"}[seq.Intn(2)]
					a := Alert{Check: check, Match: match, Span: []int{begin, begin + len(match)}}
					f.AddAlert(a, blk, len(f.Lines), 0, seq.Intn(2) == 0)
				}
			}
			return f.Alerts
		}

		want, got := run(false), run(true)
		if !reflect.DeepEqual(got, want) {
			for i := range want {
				if i >= len(got) || !reflect.DeepEqual(got[i], want[i]) {
					t.Fatalf("round %d, alert %d: copies place %+v, live masks %+v", round, i, want[i], got)
				}
			}
			t.Fatalf("round %d: %d alerts with copies, %d with live masks", round, len(want), len(got))
		}
		if len(want) == 0 {
			t.Fatalf("round %d placed nothing", round)
		}
	}
}
