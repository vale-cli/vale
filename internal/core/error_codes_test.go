package core

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestErrorCodes(t *testing.T) {
	cause := errors.New("m")
	cases := []struct {
		err         error
		code, title string
	}{
		{NewE100("x", cause), "E100", "[x] Runtime error"},
		{NewUsageError("--glob", cause), "E101", "[--glob] Invalid usage"},
		{NewDocumentError("a.md", cause), "E102", "[a.md] Unreadable document"},
		{NewSyncError("sync", cause), "E103", "[sync] Sync failed"},
		{NewConfigError("config", cause), "E200", "[config] Configuration error"},
	}
	for _, c := range cases {
		var ve *Error
		if !errors.As(c.err, &ve) || ve.Code != c.code {
			t.Errorf("%v: want code %s", c.err, c.code)
			continue
		}
		if !strings.Contains(StripANSI(ve.Error()), c.code+" "+c.title) {
			t.Errorf("%s: banner lacks %q:\n%s", c.code, c.title, ve.Error())
		}
	}

	// Vale's own error keeps its code when it is wrapped again.
	var ve *Error
	if errors.As(NewE100("outer", NewUsageError("--glob", cause)), &ve); ve.Code != "E101" {
		t.Errorf("rewrapped as %s", ve.Code)
	}
}

func TestJoin(t *testing.T) {
	a, b, c := NewE100("a", errors.New("1")), NewE100("b", errors.New("2")), NewE100("c", errors.New("3"))
	if Join(nil) != nil {
		t.Error("no errors is no error")
	}
	if Join([]error{a}) != a { //nolint:errorlint // the one error, itself
		t.Error("one error is itself")
	}
	var many Errors
	if !errors.As(Join([]error{a, Join([]error{b, c})}), &many) || len(many) != 3 {
		t.Errorf("want three errors, flat: %v", many)
	}
}

func TestDisplayPath(t *testing.T) {
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if got := DisplayPath(filepath.Join(wd, "styles", "A.yml")); got != "styles/A.yml" {
		t.Errorf("inside the working directory: %q", got)
	}
	outside := filepath.Join(filepath.Dir(wd), "other", "A.yml")
	if got := DisplayPath(outside); got != filepath.ToSlash(outside) {
		t.Errorf("outside it: %q", got)
	}
	if got := DisplayPath("rel/A.yml"); got != "rel/A.yml" {
		t.Errorf("already relative: %q", got)
	}
}
