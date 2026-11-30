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
