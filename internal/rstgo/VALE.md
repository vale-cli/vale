# Where this is from

`github.com/jdkato/rstgo` at `c506aeb5184d`, the Go port of Docutils that Vale
converts with, kept here so the linter can read its tree and not only
its HTML. `LICENSE` and `NOTICE` are its own.

Left out: the commands, the scripts, and the test corpus with the tests
that read it (they run in the module's own repository).

A change made here is marked `Vale:` where it is made, and listed below.

- `api.go`, `settings.go`, `htmlwriter.go`: `Options.SourceLines` puts the
  line a node was read from on its element as `data-vale-line`; a title's
  is its text's line, where Docutils keeps its underline's. Off, the output
  is as it was. `vale_test.go` holds the lines.
