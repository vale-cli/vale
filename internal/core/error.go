package core

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/vale-cli/vale/v3/internal/system"
)

// An Error is a failure of Vale itself rather than a finding in a document.
// Its code says what kind: E201 is a value in a file, and has a position;
// the others have a context instead.
//
// It keeps its parts apart and is formatted only when shown, so the JSON and
// line outputs read the fields instead of parsing a rendered message back.
type Error struct {
	Code string

	// Context says what the error is about: a flag, a command, or the file
	// being linted. An E201 has a position instead.
	Context string

	Path string // the file holding the invalid value
	Line int    // 1-based; 0 when the value couldn't be placed
	Span int    // 1-based column of the value

	// Excerpt is the lines around Line, shown above the message.
	Excerpt []ExcerptLine

	Msg string
}

// An ExcerptLine is one line of an Error's excerpt.
type ExcerptLine struct {
	Number int
	Text   string
	Marked bool // the line the error is about
}

// Error renders the banner shown on a terminal:
//
//	<code> <title>
//
//	<excerpt>
//	<msg>
//
//	Execution stopped with code 2.
func (e *Error) Error() string {
	title := fmt.Sprintf("[%s] %s", Printable(e.Context), titles[e.Code])
	if e.Code == codeValue {
		title = fmt.Sprintf("Invalid value [%s:%d:%d]:", Printable(DisplayPath(e.Path)), e.Line, e.Span)
	}

	// The message and the excerpt may quote a file.
	msg := Printable(e.Msg)
	body := msg
	if len(e.Excerpt) > 0 {
		var sb strings.Builder
		for _, l := range e.Excerpt {
			mark := " "
			if l.Marked {
				mark = "*"
			}
			fmt.Fprintf(&sb, "%s%s %s\n", styleGutter(l.Number), mark, Printable(l.Text))
		}
		body = sb.String() + "\n" + msg
	}

	return fmt.Sprintf("%s %s\n\n%s\n\n%s",
		styleCode(e.Code),
		title,
		body,
		styleStopped("Execution stopped with code 2."))
}

// Errors are the errors of one step that could go on past the first, such
// as loading a style with two broken rules. Each is shown on its own.
type Errors []error

func (e Errors) Error() string {
	msgs := make([]string, len(e))
	for i, err := range e {
		msgs[i] = err.Error()
	}
	return strings.Join(msgs, "\n")
}

func (e Errors) Unwrap() []error { return e }

// Join is errs as one error: nil for none, the error itself for one.
func Join(errs []error) error {
	var all Errors
	for _, err := range errs {
		var many Errors
		if errors.As(err, &many) {
			all = append(all, many...)
		} else if err != nil {
			all = append(all, err)
		}
	}
	switch len(all) {
	case 0:
		return nil
	case 1:
		return all[0]
	}
	return all
}

// DisplayPath is path as a person reads it: relative to the working
// directory when it is inside it, and with forward slashes.
func DisplayPath(path string) string {
	if wd, err := os.Getwd(); err == nil && filepath.IsAbs(path) {
		if rel, rErr := filepath.Rel(wd, path); rErr == nil && filepath.IsLocal(rel) {
			path = rel
		}
	}
	return filepath.ToSlash(path)
}

type errorCondition func(position int, line, target string) bool

// placed is where annotate found a value, and the lines around it.
type placed struct {
	line, span int
	excerpt    []ExcerptLine
}

// annotate finds the first line finder accepts and returns it with up to two
// lines either side. A value that isn't found has no line and no excerpt.
func annotate(file []byte, target string, finder errorCondition) (placed, error) {
	var all []ExcerptLine
	at := placed{span: 1}

	scanner := bufio.NewScanner(bytes.NewBuffer(file))
	for idx := 1; scanner.Scan(); idx++ {
		if at.line != 0 && idx-at.line > 2 {
			break
		}
		text := StripANSI(scanner.Text())
		marked := at.line == 0 && finder(idx, text, target)
		if marked {
			at.line = idx
			if target != "" {
				at.span = strings.Index(text, target) + 1
			}
		}
		all = append(all, ExcerptLine{Number: idx, Text: text, Marked: marked})
	}
	if err := scanner.Err(); err != nil {
		return placed{}, err
	} else if at.line == 0 {
		return at, nil
	}

	for _, l := range all {
		if at.line-l.Number < 3 {
			at.excerpt = append(at.excerpt, l)
		}
	}
	return at, nil
}

// Warn reports something the user should know about but that doesn't stop the
// run -- a key we don't recognize, say.
//
// It goes to stderr to stay clear of `--output=JSON` and the other formats a
// caller parses, which are written to stdout.
func Warn(msg string) {
	fmt.Fprintf(os.Stderr, "%s %s\n", styleWarning("W101"), msg)
}

// Codes for an error that has no position in a file. E100 is the one Vale
// didn't expect; the rest name whose move it is.
const (
	codeRuntime  = "E100" // something failed while Vale ran
	codeUsage    = "E101" // a flag or an argument is wrong
	codeDocument = "E102" // a document couldn't be read or parsed
	codeSync     = "E103" // a package, model or grammar couldn't be fetched
	codeConfig   = "E200" // the configuration is missing or can't be read
	codeValue    = "E201" // a value in a configuration file or a rule
)

var titles = map[string]string{
	codeRuntime:  "Runtime error",
	codeUsage:    "Invalid usage",
	codeDocument: "Unreadable document",
	codeSync:     "Sync failed",
	codeConfig:   "Configuration error",
}

// newError wraps err under code, with a context that says what it is
// about. An error that is already Vale's own passes through unchanged, so
// it isn't shown as a banner inside another.
func newError(code, context string, err error) error {
	var ve *Error
	if errors.As(err, &ve) {
		return err
	}
	return &Error{Code: code, Context: context, Msg: err.Error()}
}

// NewE100 creates an error for a failure Vale didn't expect.
func NewE100(context string, err error) error {
	return newError(codeRuntime, context, err)
}

// NewUsageError creates an E101: a flag or an argument is wrong.
func NewUsageError(context string, err error) error {
	return newError(codeUsage, context, err)
}

// NewDocumentError creates an E102: the document at path couldn't be read
// or parsed.
func NewDocumentError(path string, err error) error {
	return newError(codeDocument, path, err)
}

// NewSyncError creates an E103: something `vale sync` fetches failed.
func NewSyncError(context string, err error) error {
	return newError(codeSync, context, err)
}

// NewConfigError creates an E200: the configuration is missing or can't be
// read, with no line to point at.
func NewConfigError(context string, err error) error {
	return newError(codeConfig, context, err)
}

// NewE201 creates an error about an invalid value in the file at path,
// placed at the first line finder accepts.
func NewE201(msg, value, path string, finder errorCondition) error {
	f, err := system.ReadFile(path)
	if err != nil {
		return NewConfigError(filepath.Base(path), errors.New(msg))
	}

	at, err := annotate(f, value, finder)
	if err != nil {
		return NewConfigError(filepath.Base(path), err)
	}

	return &Error{
		Code: "E201", Path: path, Line: at.line, Span: at.span,
		Excerpt: at.excerpt, Msg: msg,
	}
}

// NewE201FromTarget creates an E201 at the first line containing value.
func NewE201FromTarget(msg, value, file string) error {
	return NewE201(
		msg,
		value,
		file,
		func(_ int, line, target string) bool {
			return strings.Contains(line, target)
		})
}

// NewE201FromPosition creates an E201 at a given line.
func NewE201FromPosition(msg, file string, goal int) error {
	return NewE201(
		msg,
		"",
		file,
		func(position int, _, _ string) bool {
			return position == goal
		})
}

// NewE201FromKey creates an E201 at the line of a configuration file that
// sets key to a value match accepts, searched across the files the run
// loaded. It falls back to an E100 when none of them does.
func NewE201FromKey(cfg *Config, key string, match func(value string) bool, msg string) error {
	// hit is the value that matched, so the column points at it.
	var hit string
	names := func(_ int, line, _ string) bool {
		k, v, found := strings.Cut(line, "=")
		if !found || strings.TrimSpace(k) != key {
			return false
		}
		for _, item := range strings.Split(v, ",") {
			if item = strings.TrimSpace(item); match(item) {
				hit = item
				return true
			}
		}
		return false
	}
	for _, path := range cfg.ConfigFiles {
		f, err := system.ReadFile(path)
		if err != nil {
			continue
		}
		if at, aErr := annotate(f, "", names); aErr == nil && at.line != 0 {
			return NewE201(msg, hit, path, names)
		}
	}
	return NewConfigError(key, errors.New(msg))
}
