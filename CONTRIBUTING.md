# Contributing

Thanks for looking. This tool reads people's private chats, so the first rules
are about data; read [AGENTS.md](AGENTS.md), which applies to people as much as
to AI tools.

## The short version

- **Never put real data anywhere public**: not in a commit, an issue, a pull
  request, a screenshot or a test. Not a name, a number, a message, a group
  name, a link someone sent, a draft or your page key. Use invented data:
  numbers in +44 7700 900xxx, links on `example.org`, `example.com` or
  `*.example`, and the cast in `internal/demo`.
- **To look at the page or take a screenshot, use `wa admin --demo`.** It builds a
  made-up world in a temporary folder and never opens your own chats.
- **Keep it read-only.** The page has seven fixed actions and a test that pins
  them; `wa` never sends anything. A change that adds an action, a network call
  or a way to send needs a discussion first.
- **Do not touch `internal/paths` or `cmd/wa-snapshot` casually.** Any change
  there changes the `wa-snapshot` binary, and macOS ties its Full Disk Access
  grant to the exact binary: every user would have to grant it again. Bump its
  version by hand only when its behaviour must change.

## Building and testing

```sh
make check     # gofmt, go vet and go test ./...
make build     # dist/darwin-ARCH/{wa,wa-snapshot}
make test-scripts   # install.sh against a throwaway HOME (macOS)
```

Every test package starts with `testenv.Run` so your own HOME, snapshot and
state file are never read; `internal/policy` fails if a package forgets. Tests
build their own databases from invented rows. If you change a dependency,
regenerate the licence notices: `go mod download && go run scripts/notices.go`.

## Reporting a bug

Say what you ran and what you expected, with invented or removed data. If a
command stopped working after a WhatsApp update, the output of `wa schema`
(table and column names only) is the most useful thing you can paste.

For a security problem, see [SECURITY.md](SECURITY.md) and do not open an issue.

## Pull requests

Small and focused, with a test that fails without the change. Say in the
description how you checked it and, if it touches the page, attach a screenshot
taken from `wa admin --demo`.

## Licence of your contribution

The project is under the [Apache License 2.0](LICENSE). By opening a pull
request you agree that your contribution is licensed the same way (section 5 of
the licence) and that you have the right to give it. There is no separate
agreement to sign, and you keep the copyright in what you wrote.
