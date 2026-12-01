package core

// AlertLevels holds the possible values for "level" in an external rule.
var AlertLevels = []string{"suggestion", "warning", "error"}

// LevelToInt allows us to easily compare levels in lint.go.
var LevelToInt = map[string]int{
	"suggestion": 0,
	"warning":    1,
	"error":      2,
}

// An Action represents a possible solution to an Alert.
type Action struct {
	Name   string   // the name of the action -- e.g, 'replace'
	Params []string // a slice of parameters for the given action
	// Exact is a fix used as it is written, for a rule that reads the page
	// as written: what it suggests is not trimmed, and what it removes
	// takes no space with it. A rule about prose wants both done, since a
	// word taken out leaves two spaces; a rule about markup is often about
	// nothing but the space.
	Exact bool `json:",omitempty"`
}

// An Alert represents a potential error in prose.
type Alert struct {
	Action         Action   // a possible solution
	Suggestions    []string // what Action resolves to, when known at lint time
	Groups         []string `json:",omitempty"` // the matched token's capture groups
	Span           []int    // the [begin, end] location within a line
	Offset         []string `json:"-"` // tokens to ignore before this match
	Check          string   // the name of the check
	Description    string   // why `Message` is meaningful
	Link           string   // reference material
	Message        string   // the output message
	Severity       string   // 'suggestion', 'warning', or 'error'
	Match          string   // the actual matched text
	Line           int      // the source line
	Limit          int      `json:"-"` // the max times to report
	Hide           bool     `json:"-"` // should we hide this alert?
	HasByteOffsets bool     `json:"-"` // Span holds byte offsets into the raw document

	// BlockSpan is Span as the rule first reported it, in runes of its
	// block's text, kept when the alert was then placed in the document. It
	// is what lets the alert be placed again once the block has moved.
	BlockSpan []int `json:"-"`

	// skipOcc is how many acceptable occurrences of Match precede this one
	// within its block, so the locate-by-search can skip exactly that many
	// rather than land on the first.
	skipOcc int
}

// FormatAlert ensures that all required fields have data.
func FormatAlert(a *Alert, limit int, level, name string) {
	if a.Severity == "" {
		a.Severity = level
	}
	if a.Check == "" {
		a.Check = name
	}
	a.Limit = limit
	a.Message = WhitespaceToSpace(a.Message)
	if a.Suggestions == nil {
		a.Suggestions = []string{}
	}
}

// ByPosition sorts Alerts by line and column.
type ByPosition []Alert

func (a ByPosition) Len() int      { return len(a) }
func (a ByPosition) Swap(i, j int) { a[i], a[j] = a[j], a[i] }
func (a ByPosition) Less(i, j int) bool {
	ai, aj := a[i], a[j]

	if ai.Line != aj.Line {
		return ai.Line < aj.Line
	}
	return ai.Span[0] < aj.Span[0]
}

// ByName sorts Files by their path.
type ByName []*File

func (a ByName) Len() int      { return len(a) }
func (a ByName) Swap(i, j int) { a[i], a[j] = a[j], a[i] }
func (a ByName) Less(i, j int) bool {
	ai, aj := a[i], a[j]
	return ai.Path < aj.Path
}
