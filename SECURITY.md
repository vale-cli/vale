# Security Policy

## Supported versions

Security fixes go into the latest release. There are no long-term support
branches: if you are on an older version, upgrading is the fix.

| Version                                                            | Supported          |
| ------------------------------------------------------------------ | ------------------ |
| [Latest release](https://github.com/vale-cli/vale/releases/latest) | :white_check_mark: |
| Anything earlier                                                   | :x:                |

## Reporting a vulnerability

Report privately through GitHub, using
[Report a vulnerability](https://github.com/vale-cli/vale/security/advisories/new)
on the Security tab. That opens an advisory visible only to you and the
maintainers.

Please do not open a public issue for something you believe is exploitable.

Include what you have: the version (`vale --version`), the platform, and a
configuration and input file that reproduce it. A minimal reproduction is worth
more than a description.

You can expect an acknowledgement within a week. If a report is accepted, the
fix ships in the next release and the advisory is published with credit unless
you would rather not be named. If it is declined, you will get the reasoning,
and you are free to disclose it publicly at that point.

## What is in scope

Vale treats a project's documents as data and its configuration as code.

**Documents.** Linting a document only reports on it. A report is in scope
when a document's own content makes Vale:

- read, write, or fetch anything else, or show another file's content in its
  output
- run a program other than the converter for the document's format
- crash, or allocate without bound

**Configuration.** A `.vale.ini` and the styles, scripts, stylesheets, and
packages it names decide what Vale reads and reports, as a build file does for
a build. Vale keeps these limits on them, and a way past one is in scope:

- `vale sync` writes only into the `StylesPath`, and runs nothing from a
  package.
- A script, an action, or a grammar has no access to files, the network, or
  other programs.
- A `Transform` stylesheet can't use the network or write files.
- A configuration can't choose a program for Vale to run.
- `vale mcp` reads only the project and its `StylesPath`, and writes only
  through its `sync` tool.

[Security and privacy](https://docs.vale.sh/topics/security) describes each limit.

## What is not

- Configuration choosing what Vale reads. A `StylesPath`, a dictionary, a
  vocabulary, or a stylesheet can be anywhere on the machine, and a stylesheet
  can read other XML files. Running Vale with a configuration is running that
  configuration: review a change to one as you would a change to a build
  script.
- Symbolic links. Vale follows them, as most tools do. A link in a project is
  linted as the file it leads to, and `vale fix --apply` writes to that file.
  To lint a checkout you don't trust, clone it with
  `git clone -c core.symlinks=false`, which checks links out as plain files.
- A rule reporting the wrong thing, or missing something, is a bug rather than
  a vulnerability. Open an issue.
- Packages are code you choose to install. `vale sync` fetches what your
  configuration names, and a package you do not trust can change what Vale
  reports. Treat `Packages` entries as you would any other dependency.
- Slowness on deliberately pathological input given to a linter you run over
  your own files. A pattern that takes a long time on a crafted document is a
  performance problem; report it as one.
