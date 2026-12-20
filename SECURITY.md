# Security

whatsapp-local handles other people's private conversations, so a leak is the
worst kind of bug here. Please report one privately.

## Reporting a vulnerability

Use GitHub's private reporting: the **Security** tab of the repository, then
**Report a vulnerability**. Please do not open a public issue for it, and never
put real chat content, names, numbers or your page key in a report: describe
the problem with invented data (`wa admin --demo` builds a world you can use).

You will get an answer as soon as a person can read it; this is a small
project with no promised response time and no bounty.

## What counts

- Anything that sends chat content off the Mac, or makes `wa` connect anywhere
  (it must not: `internal/policy` pins it).
- The page (`wa admin`) showing chats to a page, program or user that does not
  hold the key, a way around its checks, or a way to make it send, open or
  change more than its seven fixed actions.
- The Private view (`wa admin --private`) showing a name, number or message.
- `wa-snapshot` copying a file it must refuse (the key stores), or writing to
  WhatsApp's container.
- `wa mcp` offering a tool that sends, opens, refreshes or runs SQL.
- Files written with looser permissions than the documentation says.

## What does not count

- Anything that needs another program already running as you: the snapshot is
  readable by every process of your account, as the README says.
- What your own AI tool or its provider does with text `wa mcp` returns to it.

## Supported versions

The latest release, or `main`, until there is more than one.
