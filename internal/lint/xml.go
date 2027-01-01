//go:build !js

package lint

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"

	"github.com/vale-cli/vale/v3/internal/core"
	"github.com/vale-cli/vale/v3/internal/system"
)

func (l *Linter) lintXML(file *core.File) error {
	var out bytes.Buffer
	var eut bytes.Buffer

	xsltproc := system.Which([]string{"xsltproc", "xsltproc.exe"})
	if xsltproc == "" {
		return core.NewDocumentError(file.Path, errors.New("xsltproc not found; it's needed to read XML"))
	} else if file.Transform == "" {
		return core.NewDocumentError(
			file.Path,
			errors.New("no XSLT transform provided; set Transform in this file's section"))
	}

	src, err := ownDoctype(file.Content)
	if err != nil {
		return core.NewDocumentError(file.Path, err)
	}

	args := append([]string{}, xsltArgs...)
	args = append(args, []string{file.Transform, "-"}...)

	ctx, cancel := context.WithTimeout(context.Background(), xsltLimit)
	defer cancel()
	cmd := exec.CommandContext(ctx, xsltproc, args...)
	cmd.Stdin = strings.NewReader(src)
	cmd.Stdout = &out
	cmd.Stderr = &eut

	if err = cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return core.NewDocumentError(file.Path, fmt.Errorf("xsltproc did not finish within %s", xsltLimit))
		}
		return core.NewDocumentError(file.Path, errors.New(eut.String()))
	}

	return l.lintHTMLTokens(file, out.Bytes(), 0)
}

// A converter Vale starts is given this long: xsltLimit for one file's
// transform, ditaLimit for one topic, and ditaBatchLimit for a run's
// topics converted together.
var (
	xsltLimit      = time.Minute
	ditaLimit      = 5 * time.Minute
	ditaBatchLimit = 30 * time.Minute
)
