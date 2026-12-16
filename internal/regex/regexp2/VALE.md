# What differs from v2.5.7

Each change is marked `Vale:` where it is made.

- `syntax/charclass.go`, `mayOverlapByEnumeration`: two sets of ranges
  are compared by their ranges, not by asking of every character of one
  whether the other holds it. The answer is the same. A class written as
  what it leaves out is kept as the ranges around that, a million
  characters of them, and compiling the Markdown styles' patterns spent
  250 ms here: most of what linting one file took.
- `syntax/prefix.go`, `leadsWithBol`; `syntax/code.go`, `Code.LeadsWithBol`;
  `runner.go`, `findFirstCharDefault`: a pattern every match of which
  starts at a line's start (`^` under `(?m)`, through a choice and a
  group) passes over the rest of a line it failed on. `getAnchors`
  recorded `^` and nothing read it, and it stops at a choice, which is
  what a rule's tokens are joined into. `vale_test.go` holds it to what
  the pattern found before.
- `syntax/charclass.go`, `(*CharSet).Holds`; `runner.go`: a class is
  read through its pointer, not copied for each character asked of it,
  and a loop over a class or over all but one character runs left to
  right in a loop of its own.
- `syntax/writer.go`, `beginningThroughChoice`: a pattern each branch of
  which opens with `\A` or `\G` is anchored, as one without a choice
  already was, and is tried once and not at every character.
- `runes.go`, `Runes`; `regexp.go`, `getRunes`: the last few long texts
  are kept with their runes. A page is asked of by every rule in turn,
  and each asking spelled it out again: 3% of a large run. The runes are
  shared, and nothing writes to them.
- `syntax/prefix.go`, `oneLine`; `syntax/code.go`, `Code.OneLine`;
  `runes.go`, `(*Regexp).OneLine`: whether no match of a pattern can
  hold a newline, read from its shape. Vale asks it before passing over
  a line whose matches would all be thrown away.
- `regexp.go`, `ErrMatchTimeout`; `runner.go`, `CheckTimeout`: a match
  out of time is an error a caller can test for, and it no longer quotes
  the whole input.
