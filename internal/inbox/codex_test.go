package inbox

import (
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"

	"kamacu/internal/codex"
)

func TestCodexCardLimits(t *testing.T) {
	q := codex.Question{Title: "Which format?\n" + strings.Repeat("界", 1800)}
	for i := range 12 {
		q.Options = append(q.Options, fmt.Sprintf("Option %d", i+1))
	}
	card := codexCard(q)
	if err := validate(card); err != nil || len(card.Options) != 10 ||
		!strings.Contains(card.Context, q.Title) || !strings.Contains(card.Explanation, "12. Option 12") ||
		strings.Contains(card.Summary, "\n") || utf8.RuneCountInString(card.Summary) > MaxHeadlineCharacters {
		t.Fatal("invalid card or lost choices", err)
	}
	q.Options = append(q.Options, strings.Repeat("🟧", 4000))
	card = codexCard(q)
	if err := validate(card); err != nil || !strings.Contains(card.Context, "Shift+←") ||
		!strings.HasSuffix(card.Context, "Read the full question in Codex.") {
		t.Fatal("invalid truncated card", err)
	}
}
