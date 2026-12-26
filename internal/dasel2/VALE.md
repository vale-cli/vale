# What differs from dasel v2.8.1

This is the selector half of [dasel](https://github.com/TomWright/dasel)
v2.8.1, under its own license (see `LICENSE`). A View's `expr` written for
dasel v2 is run by it, on a document Vale has already read.

- The readers and writers of files are left out: `storage`, the command,
  and all of `dencoding` but its ordered map.
- An error wrapped with `%w` is passed as an `error`: `go vet` refuses a
  pointer there, and a test run stops on it. The error is the same one.

Nothing else is changed.
