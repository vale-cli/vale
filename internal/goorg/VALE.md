# Where this is from

`github.com/niklasfasching/go-org` at v1.7.0, its `org` package: the Org
parser and HTML writer Vale converts with, kept here so a block can say
where it was read. `LICENSE` is its own (MIT).

Left out: the command, `blorg`, the tests and their data, and `fuzz.go`.

A change made here is marked `Vale` where it is made, and listed below.

- `document.go`, `paragraph.go`, `headline.go`, `list.go`: `ParseLines`
  is `Parse` with each paragraph, headline and list item keeping the line
  of the input it starts on (`Paragraph.Line`, `Headline.Line`,
  `ListItem.Line`). The tokens are the input's lines
  in order, so that holds inside a list item and a block too; a document
  parsed on the way, a macro's or a setup file's, keeps none.
- `html_writer.go`: `HTMLWriter.LineAttr` is asked for an attribute to
  write on those. Unset, the output is as it was.
- `drawer.go`, `inline.go`: a `Paragraph` made there says it has no line.
