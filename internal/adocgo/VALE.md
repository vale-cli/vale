# Where this is from

`github.com/jdkato/adocgo` at `e6a6d671a1c3`, the Go port of Asciidoctor that Vale
converts with, kept here so the linter can read its tree and not only
its HTML. `LICENSE` and `NOTICE` are its own.

Left out: the commands, the scripts, and the test corpus with the tests
that read it (they run in the module's own repository).

A change made here is marked `Vale:` where it is made, and listed below.

- `reader.go`, `parser.go`, `node.go`: a block knows the line of the file
  it starts on (`Block.Lineno`), where the reader's lines are the file's in
  order: at the top level and inside a delimited block, not inside a list
  item, a table cell or an include. `Reader.Mark` records it; it did
  nothing.
- `document.go`, `html5.go`: `Options.SourceLines` puts that line on the
  block's element as `data-vale-line`. Off, the output is as it was.
  `vale_test.go` holds the lines.
