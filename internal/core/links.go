package core

// LinkSet is what a document links to and what it can be linked to at.
type LinkSet struct {
	Links   []Link   `json:"links"`
	Anchors []Anchor `json:"anchors"`

	// Includes are the files the document pulls into itself: kind
	// "include", or "import" for MDX.
	Includes []Link `json:"includes,omitempty"`
}

// Link is a reference from a document: a hyperlink or an image.
type Link struct {
	// Kind is "link" or "image".
	Kind string `json:"kind"`

	// Target is the URL as written, after the converter resolved any
	// reference: `[x][ref]` reports the URL its definition gives.
	Target string `json:"target"`

	// Text is the link's text, or an image's alternative text.
	Text string `json:"text"`

	// Line is the 1-based line of the target in the source. A reference-style
	// link's target is on its definition's line.
	Line int `json:"line"`

	// Span is the target's 1-based, inclusive character columns on Line, as
	// an alert's span is. It is absent when the target is not in the source
	// as written, and Line is then the nearest place found.
	Span []int `json:"span,omitempty"`

	// Resolved is the file a link by name resolves to, when a caller has
	// looked it up.
	Resolved string `json:"resolved,omitempty"`
}

// Anchor is a place in a document that a fragment can point at: a heading's
// id, or any element's.
type Anchor struct {
	ID string `json:"id"`

	// Text and Level are a heading's; an anchor on another element has
	// neither.
	Text  string `json:"text,omitempty"`
	Level int    `json:"level,omitempty"`

	Line int `json:"line"`
}

// Block is a piece of a document as its converter made it. Every non-blank
// line of a document is in one block.
type Block struct {
	// Kind is "heading", "paragraph", "list", "table", "code", "quote",
	// "image", "figure", "rule", "math", "media", "details", "text" (prose
	// the converter wrote outside any block), "frontmatter", or "raw":
	// source the converter showed nothing for.
	Kind string `json:"kind"`

	// Level is a heading's, 1 to 6.
	Level int `json:"level,omitempty"`

	// Start and End are the block's 1-based, inclusive lines in the source,
	// with its markup: fences, delimiters, attribute lines, underlines.
	Start int `json:"start"`
	End   int `json:"end"`

	// Prose is whether the block's text is prose to write and lint.
	Prose bool `json:"prose"`

	// Class is the element's class, or its container's: an AsciiDoc
	// `admonitionblock note`, a reST `note`.
	Class string `json:"class,omitempty"`

	// HTML is what the converter made of the block. A raw block has none.
	HTML string `json:"html,omitempty"`

	// Children are a container's blocks: an admonition's paragraphs, a tab
	// set's tabs, a titled listing's title and code. Kind is "container".
	Children []Block `json:"children,omitempty"`
}
