# Where `module/src/typst2vast.rs` is from

`typst2vast` 0.2.0 from crates.io (`github.com/jdkato/typst2vast`, MIT):
its `src/lib.rs`, kept here so a block can say where it was read. The
module depended on the crate; it now depends on `typst-syntax` alone, at
the version the crate used.

A change made here is marked `Vale:` where it is made, and listed below.

- `to_vale_ast_placed`: `to_vale_ast` with each heading, paragraph and
  list item written at the top level saying where in the document it
  starts, in bytes, as `data-vale-pos`. Content inside a function call's
  brackets says nothing. `to_vale_ast` writes what it did.

`lib.rs` exports it as `t2v_convert_placed`. After a change, run
`build.sh` and commit `typst.wasm`.
