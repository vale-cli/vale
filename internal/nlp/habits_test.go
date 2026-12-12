package nlp

import "testing"

func TestHabitCounts(t *testing.T) {
	for _, tt := range []struct {
		text string
		name string
		want int
	}{
		{"It runs; it stops; it runs again.", "semicolons", 2},
		{"The parser knows — and says so.", "em_dashes", 1},
		{"The file (JSON or YAML) is read once.", "parentheses", 1},
		{"Pick one: 1) or 2) or (a).", "parentheses", 0},
		{"It works! Really!", "exclamations", 2},
		{"Use a != b in the check.", "exclamations", 0},
		{"Is it? Who knows?", "questions", 2},
		{"See /search?q=vale for more.", "questions", 0},
		{"I think my notes help me.", "first_person", 3},
		{"In Roman numerals, IV is four.", "first_person", 0},
		{"We ship our docs with us.", "first_person_plural", 3},
		{"You know your own style.", "second_person", 2},
		{"It doesn't, and it's fine; we'll see.", "contractions", 3},
		{"The page's headings are checked.", "contractions", 0},
		{"I'm sure we're close, and you're right.", "first_person", 1},
		{"I'm sure we're close, and you're right.", "first_person_plural", 1},
		{"I'm sure we're close, and you're right.", "second_person", 1},
		{"I'm sure we're close, and you're right.", "contractions", 3},
		{"Your page's title is yours.", "second_person", 2},
	} {
		if got := HabitCounts(tt.text)[tt.name]; got != tt.want {
			t.Errorf("HabitCounts(%q)[%q] = %d, want %d", tt.text, tt.name, got, tt.want)
		}
	}
}
