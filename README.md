# whatsapp-local

Ask questions about your own WhatsApp from the Mac it runs on: which groups
you are in, who is in them, who you share groups with, what was said.
Read-only and local. Nothing here sends a message, logs in as a new device
or talks to WhatsApp's servers. `wa open` opens a chat in WhatsApp with your
text typed in; you read it and press Send.

> **Unofficial.** whatsapp-local is an independent project. It is not made,
> endorsed or supported by WhatsApp or Meta, and "WhatsApp" is their trademark.
> It reads the files WhatsApp Desktop keeps on your own Mac. It never connects
> to WhatsApp, sends nothing and logs in as nothing. WhatsApp's own terms still
> apply to you: read them before you rely on this.

Want to see it before installing anything? `wa admin --demo` shows the page on
invented people and numbers (see Demo mode below), without WhatsApp.

## What it looks like

These screenshots are the demo mode: every person, number and message in them is
invented.

![Today: the chats that need you, most pressing first](docs/images/today.png)

![Chats, with a thread open](docs/images/chats.png)

![Private view: the same page with names, numbers and messages hidden before they reach the browser](docs/images/private.png)

## Requirements

- A Mac (Apple Silicon or Intel) with the native WhatsApp Desktop app signed in,
  the one that keeps its data in
  `~/Library/Group Containers/group.net.whatsapp.WhatsApp.shared`.
- Go, only if you build it from source (the version named in `go.mod`). There is
  no cgo, so no C compiler, no database server and no other dependency.
- It has been tried against WhatsApp 26.45 and 27.1.19. WhatsApp changes its
  database without notice. If a command breaks after an update, open an issue
  with the output of `wa schema` (table and column names only, never chat
  content).
- If `wa` reports `no ChatStorage.sqlite` after a WhatsApp update, log in to
  WhatsApp Desktop again, then run `wa refresh`. To keep your old snapshot, copy
  `~/Library/Application Support/whatsapp-local/snapshot` first: the next good
  copy replaces it. Join requests from before may no longer show.
- macOS only: WhatsApp keeps its data elsewhere on Windows and Linux, and the
  Full Disk Access and launchd parts are macOS features.

## How it works

WhatsApp Desktop for macOS keeps your chats in SQLite databases in its group
container, `~/Library/Group Containers/group.net.whatsapp.WhatsApp.shared/`
(`ChatStorage.sqlite`, `ContactsV2.sqlite`, ...). macOS protects that folder:
a process without Full Disk Access gets `Operation not permitted`.

```
WhatsApp.app ──writes──> group container (protected)
                               │  read-only, consistent copy (VACUUM INTO)
launchd ──starts──> wa-snapshot  (the only program with Full Disk Access)
                               │
                               v
        ~/Library/Application Support/whatsapp-local/snapshot/  (0700)
                               │  read-only
                               v
                     wa groups / members / people / search ...
```

- `wa-snapshot` copies `ChatStorage.sqlite` (chats, groups, members,
  messages), `ContactsV2.sqlite` (address book) and `LID.sqlite` (maps the
  `@lid` ids WhatsApp uses in groups to phone numbers) into the snapshot
  directory, one consistent transaction per database, and writes
  `manifest.json`. The container also holds `Axolotl.sqlite`, the account's
  end-to-end encryption keys, and key-value stores: wa-snapshot refuses to
  copy them, even when asked with `-only`. It opens the source read-only and
  never writes to the container. It is tiny and its version is set by hand: macOS ties the
  Full Disk Access grant to the exact binary, so a rebuild with a new version
  needs a new grant.
- launchd starts `wa-snapshot`, so the grant belongs to `wa-snapshot` alone,
  not to Terminal or to Claude. The agent has no schedule until you ask for one
  (`wa schedule on`): it runs when `wa refresh` asks for it, or on that timer.
- `wa` reads the snapshot (read-only, `query_only`) and needs no special access.

## Install

Two ways, and both end with `scripts/install.sh`.

**From a release, no Go needed.** Download the archive for your Mac (`arm64` for
Apple Silicon, `amd64` for Intel) and `SHA256SUMS` from the
[latest release](https://github.com/baditaflorin/whatsapp-local/releases/latest),
check it, unpack it and run the script. The release page has the exact
commands. The programs are not signed by Apple: it says what that means for you
(a browser download needs one `xattr` command, a `curl` download does not).

**From source:**

```sh
git clone https://github.com/baditaflorin/whatsapp-local.git
cd whatsapp-local
make check build      # gofmt, vet and the tests, then dist/darwin-ARCH/{wa,wa-snapshot}
sh scripts/install.sh # ~/.local/bin/{wa,wa-snapshot}, loads the launchd agent
```

`make install` does the last two steps in one go. Put `~/.local/bin` on your
`PATH` if it is not already.

Then, once: System Settings > Privacy & Security > Full Disk Access, add
`~/.local/bin/wa-snapshot` (drag it from the Finder window install.sh opens,
or press + and Cmd-Shift-G to paste the path) and switch it on. Then:

```sh
wa refresh            # take a snapshot now (a few seconds)
wa status
wa doctor             # what is wrong with the setup, and the command that fixes it
```

To upgrade, unpack the new release (or build again) and run `scripts/install.sh` again. It keeps a timer set
with `wa schedule on`, and replaces `wa-snapshot` only when its own version
changed, which is the only time you must grant access again. If you build
`wa-snapshot` with a different Go version it is a different binary, and macOS may
ask for the grant again: `wa refresh` then says `Operation not permitted`.

`scripts/uninstall.sh` removes the agent and the binaries and says how to
delete the snapshot.

## Use

```sh
wa groups --limit 30                  # most recently active groups
wa groups --query hikers
wa members "Alpine"                   # JID, exact name or a unique part of it
wa people --query maya                # with how many groups you share
wa person +447700900123               # who it is, which groups you share
                                      # (you are left out of people and
                                      # marked "(you)" in members)
wa messages "Alpine" --since 30d
wa search "retreat" --since 2026-09-01  # text, photo/video captions and
                                        # link preview titles
wa replies --mine --since 90d         # your messages people answered with
                                      # Reply, and their replies (also the
                                      # private ones to a group message)
wa overlap "Alpine" "Hikers"          # people in both groups (--min N: in N)
wa active "Alpine" --since 90d        # who writes there: count, last message
wa unread --kind person               # chats with unread messages (or marked
                                      # unread), with the last message
wa owe                                # people who wrote last in the past
                                      # 30 days: you owe them an answer
wa followup --until 3d                # people who have not answered your last
                                      # message, sent 3 to 60 days ago
wa mentions --since 30d               # messages that @mention you, with every
                                      # @number turned into a name
wa open "Maya" --text "Hi! Are you coming in May?"
                                      # opens your chat with Maya in WhatsApp
                                      # with the text typed in; you press Send
wa open +447700900123 --print          # just print the whatsapp:// link
wa pace                               # new chats wa opened in the last hour and
                                      # day, against its limits
wa pace opened +447700900123          # only count that chat (the admin page asks
                                      # this before its Open chat link opens it)
wa schema                             # tables of this WhatsApp version
wa sql "SELECT count(*) FROM ZWAMESSAGE"
```

Every command takes `--json`.

### Replying

Drafts, templates and "done" marks live in one file on this Mac,
`~/Library/Application Support/whatsapp-local/state.json` (mode `0600`,
`WA_STATE_FILE` overrides it). Nothing here sends: `wa draft open` types the
draft into WhatsApp and you press Send.

```sh
wa inbox                              # every conversation that waits for you
                                      # (30 days): they wrote last, replied to
                                      # you, @mentioned you, or you marked it
                                      # unread; with its draft, if any
wa thread "Maya"                       # the last 30 messages, with what each
                                      # Reply quotes and @mentions named
wa draft add "Maya" --text "Hi! Yes, I'm coming in May."
wa draft add "Maya" --text -           # the text from stdin (several lines)
wa template add walk --text "Hi {first}! Are you coming on the May walk?"
wa draft add "Maya" "Tomás" +447700900123 --template walk
                                      # one draft each; {first} and {name}
                                      # filled in, nobody without a name
wa draft ls                           # drafts not sent yet (--all: every one)
wa draft show 3
wa draft edit 3 --text "Hi! Yes."
wa draft drop 3 4
wa draft open --next                  # the oldest draft, typed into WhatsApp
wa draft opened 3                     # only record that 3 was opened (the admin
                                      # page does this when you click its link)
wa refresh && wa draft sync           # which drafts you sent, or answered in
                                      # other words
wa done "Maya"                         # out of the inbox until Maya writes again
wa done "Alpine" --snooze 3d        # or until a date (2026-12-20)
wa done "Maya" --undo
```

### Suggested replies

wa itself never calls a model and makes no network connection. When you ask a
Claude session for suggested replies, it reads the threads and files one
suggestion per chat (`wa suggest add`, or the `suggest_add` tool). A
suggestion is only a note on this Mac, in `state.json`: it is not a draft, no
command opens or sends it, and `wa draft ls`, `wa draft open --next`, the
campaign counts, the inbox and the digest do not count it. `wa today --json`
shows it on the row of a chat that is there anyway, as `suggestion`.

```sh
wa suggest add "Maya" --text "Hi! Yes, I'm coming in May." --why "she asked on Friday"
wa suggest ls                         # the waiting ones (--all: every one)
wa suggest show 2
wa suggest accept 2                   # it becomes an ordinary draft, printed
                                      # as its id; then wa draft open as usual
wa suggest drop 2
```

Only you accept or drop: `wa suggest accept` and `wa suggest drop` are not MCP
tools. A suggestion is 1 to 1500 characters, with a reason of up to 200; a
chat keeps one waiting suggestion (a new one replaces it) and at most 30
wait at once. `accept` refuses a chat that already has an open draft.

### Outreach rounds

A round is a list of people and one text, kept as drafts: `wa` makes the
drafts, you open each one and press Send.

```sh
wa tagged retreat                     # people whose contact name matches
                                      # (a regexp, case ignored): who wrote
                                      # last, shared groups, marks, drafts
wa tagged retreat --not 2024
wa campaign add walk --template walk --tag retreat
                                      # one draft each; skips you, people
                                      # already in it, without a number or a
                                      # name, and people you never wrote to nor
                                      # share a group with (--cold)
wa campaign add walk --group "Alpine"   # only the new people get a draft
wa campaign add walk "Maya" +447700900123 --template walk
wa draft open --next --campaign walk  # next draft typed in; you press Send;
                                      # at most 25 a day (--force)
wa refresh && wa draft sync
wa campaign ls                        # to open, opened, sent, answered, no
                                      # answer after 3 days, dropped
wa campaign show walk                 # one line per person
wa campaign drop walk                 # drop the drafts not sent yet
```

A text without `{first}` or `{name}` goes to at most 5 people of a round
(`--force` for more): the same text to many people is what gets WhatsApp
accounts reported and banned, even when you press Send yourself. Use `{first}`:
`{name}` is the whole address-book name, tag words included.

### People waiting to be let into a group

When a group needs an admin's approval, WhatsApp writes a notice into it for
each person who asks to join. `wa requests` lists those people and where you
stand with each, so the ones nobody has answered do not sit there for weeks.

```sh
wa requests                           # every group, last 30 days: who asked,
                                      # when, their name and number, and
                                      # new / drafted / opened / asked / answered
wa requests "Writers Circle" --since 90d
wa template add vet --text "Hi {first}, I'm Sam from the Writers Circle. Could you send me a link to your portfolio before I add you? ..."
wa campaign add vet --requests "Writers Circle" --template vet
                                      # a draft for each person still new:
                                      # not one you wrote to, who wrote back,
                                      # who has a draft or whom you marked done
wa draft open --next --campaign vet   # types it in; you press Send
wa refresh && wa requests             # answered ones come first, with the
                                      # links they sent
wa done +447700900123                 # you turned someone down: hide them
```

The links they send are text from strangers, so each one is tagged by its host
alone, with no fetching, resolving or opening: `wa requests` says "answered, 2
links, 1 looks like a ted.com talk page", and `--json`, `wa today` and the page
carry a `link_kinds` list next to `links` (host, kind and a label). The kinds are
a ted.com page or talk page, a TEDx event site, a video link, a social profile,
another website, and "an unusual link: do not open it" (an IP number, a
punycode or non-ASCII name, a user name inside the link, any scheme but http
and https). A tag says what the host is, never that the link is good; the page
still shows the link as plain text, not as something to click.

`wa` never lets anyone in and never turns anyone down: that is yours, in the
group's Pending requests screen in WhatsApp (WhatsApp has no link for it, and
a program that clicks Accept for you is not what this tool is for). Someone
who asked to join wrote first, so a campaign never counts them as cold, and
when only their @lid is known the text goes to the clipboard.

### Who, when and what you owe

```sh
wa digest                             # one morning page: who waits and for how
                                      # long, what you promised, who is not
                                      # answering, drafts, snoozes, campaigns
wa promises                           # your messages that promise something
                                      # ("îți trimit", "revin cu", "I'll send")
                                      # with nothing from you in that chat since
wa promises --all --since 365d        # also those you followed up, with what
                                      # you sent: file, link, photo...
wa seen                               # people who read your last message and
                                      # have not answered (see the limit below)
wa joins --since 7d                   # who joined (by link), was added, left,
                                      # was removed or changed number in your
                                      # groups, whether you talk, their groups
wa timeline "Maya"                     # one page before a call: first and last
                                      # direct message, 12 months, reply times,
                                      # who owes whom, groups, Replies, drafts
wa intro "Maya" --limit 10            # who can introduce you: people in Maya's
                                      # groups, by (groups + groups they write
                                      # in) x (1 + log2(1 + your direct
                                      # messages with them, 365 days))
wa signals --tag retreat --json       # per person, for your own CRM: shared
                                      # groups, direct messages in/out over
                                      # 30/90/365 days, who owes an answer,
                                      # Replies and @mentions of you, draft and
                                      # done marks; no message text. Sending it
                                      # anywhere moves people data off this Mac
```

### Contacts for a spreadsheet

`wa contacts` lists one row per direct chat with a person (not groups, status
or yourself), newest last contact first, for a spreadsheet or CRM you keep elsewhere.

| column | meaning |
| --- | --- |
| `name` | the name WhatsApp shows |
| `phone` | digits only, empty when only an @lid is known |
| `last_contact` | time of the last message either way, RFC 3339, UTC |
| `last_from` | `you` or `them` |
| `days_quiet` | whole days from `last_contact` to now |
| `owes` | `you` when they wrote last, `them` when you did |
| `done` | a `wa done` mark is in force (nothing newer, snooze not over) |
| `written_you_90d`, `written_them_90d` | messages written each way in the last 90 days |

```sh
wa contacts                           # a table, on screen only
wa contacts --since 90d --limit 50    # only chats with a message since then
wa contacts --json                    # or --csv
wa contacts --out ~/Documents/people.csv
                                      # a CSV file (--json for JSON); prints
                                      # the row count and the file name
```

Without `--out` nothing is written. `--out` makes the file `0600` (and any
new folders `0700`), replaces an existing file in one step, refuses a path
inside a git work tree (names and numbers never belong in a repository) and
a path that exists and is not a plain file. In the CSV a cell that starts with
`=`, `+`, `-` or `@` gets a leading `'`, so a spreadsheet does not run a name
as a formula.

The limits are honest ones. It is a snapshot of the last copy (`wa refresh`
first). The rows say who wrote last, not who saw it: read receipts of direct
chats are not in WhatsApp's database, so nothing here says "seen". `owes` is
mechanical, whoever wrote last; a thank-you counts. Groups are not included,
and a chat with no written message has no row. `wa contacts` prints names and
numbers: it is not an MCP tool.

### Keeping it fresh and always on

Four commands make `wa` work without you running anything. None of them sends
a message, and none touches `wa-snapshot`, so the Full Disk Access grant stays.

```sh
wa schedule on [--every 30m]   # launchd takes a snapshot by itself, 10 min to 24 h (default 30m)
wa schedule off                # back to: only when you run wa refresh
wa schedule                    # where it stands: interval, last snapshot, how long a copy takes
wa admin install [--quiet]     # keep the page always on at 127.0.0.1:8765 (and desktop notices)
wa admin uninstall             # take it off again; the key file stays
wa doctor                      # is everything in place? ok / warn / fail, each with its fix
wa today                       # what to do next, one ranked list
wa notify --dry-run            # what the next desktop notice would say
wa notify --test               # show one test notice, to see that notices reach you
```

`wa schedule on` only adds a `StartInterval` to the installed copy of the
snapshot agent's plist and reloads it; it refuses while a snapshot is being
taken, so a copy is never cut off, and it says how long the last copy took
(17 s on the author's last run, 166 s once; it runs at low priority) and warns
when that is a large share of the interval.

`wa admin install` is a second launchd agent that runs `wa admin --service`:
the same page on `127.0.0.1`, started at login and restarted if it
stops. It prints no link and no key, so its log never holds the key; run
`wa admin` once to open the page with the key, then bookmark it. A running
agent keeps the `wa` it started with: after you install a newer `wa`, run
`wa admin install` again.

`wa today` merges what the other commands find into one row per chat, most
pressing first: answers from people you asked to join a group, snoozes that
ended, replies you owe, drafts to open, promises, and last the people who
have not answered you (listed, but not counted as needing you). The page's **Today** tab, the notices and the MCP server all use it,
so they cannot disagree. `wa doctor` checks the snapshot's age against its
schedule, the last copy's error (and says when it means Full Disk Access),
whether the snapshot opens, the schedule, `wa-snapshot`, the state file's mode,
the folders' modes and the page.

Desktop notices come from the always-on page (or `wa notify` by hand). They say
counts only, such as "2 join requests answered. Open the page: wa admin", never
a name or a message, because a notification is read over your shoulder. They
fire for an answered join request, an ended snooze, and once a day (after
09:00) for chats that have waited two days; never between 22:00 and 08:00. The
first run only remembers what is there, so turning them on does not announce
the past; `notified.json` next to `state.json` remembers what was said. A macOS
notification made this way cannot be clicked to open the page (a click opens
Script Editor), which is why it tells you the command.

The always-on page also settles your drafts. After each new snapshot it runs
`wa draft sync` by itself, so a draft you opened and sent becomes `sent` (or
`replied`, when you wrote other words) without you typing anything. It looks
once per snapshot, and only when a draft is waiting; it writes `state.json`
only when a draft changed, through the same lock the terminal uses; and it logs
one line of counts ("2 drafts moved on"), never a desktop notice. `wa doctor`
has a `drafts` check that warns when a draft was opened in WhatsApp more than
three days ago and was never seen sent.

### The admin page

A page on this Mac that shows your WhatsApp at a glance:

```sh
wa admin                # starts it and opens http://127.0.0.1:8765 in your browser with your key
wa admin --print        # prints the link with the key instead of opening it; --port N if 8765 is taken
```

### Demo mode: show it without showing anyone

```sh
wa admin --demo         # the same page on invented people, at http://127.0.0.1:8766 (--port N, --print)
```

For filming it, showing it to someone or trying a click without risk. It is
a different world, not a mask over your own chats (for those see
Private view, below): `wa admin --demo` writes a made-up snapshot
and a made-up state file into a private temporary folder and serves that, so
your own chats are never opened and no name or number can leak through a
message that a mask missed. The people are fictional, every number is in the
range Ofcom keeps for television drama (+44 7700 900xxx) and every link is on
`example.org`, `example.com` or `.example`.

- It is the real code reading the made-up files, so every tab behaves as it
  does for you: Today has an answered join request, an ended snooze, a reply
  you owe, a mention, a promise, a follow-up and a suggestion waiting.
- A purple **DEMO** bar and a `DEMO ·` tab title say so on every frame.
- It has its own port, key and cookie (`wa_demo`), so it can run next to the
  real page without replacing its key. Health shows an invented, healthy setup.
- Done, Snooze, drafts and suggestions work, and write only to the temporary
  folder. Stop it (Ctrl-C) and the folder is deleted; start it again and the
  story begins again, so a live demo can be repeated.
- **Open in WhatsApp** opens nothing: a note says what it would have done.

### Private view: your real page, with nobody on it

```sh
wa admin --private      # your own chats, names and messages hidden; read-only; http://127.0.0.1:8767
```

For showing the page you really use, on your real chats, without showing who
they are. Every page also has a **Hide names** button in its header that
turns the same thing on for that browser and **Show names** to turn it
off (the `--private` page has no way off, so it cannot be flipped by accident on
camera).

What it keeps and what it hides:

- **Real**: counts, dates and times, the kind of chat (person, group), states
  (answered, drafted, waiting), why a chat is on the list, draft numbers, the
  chart. The page works as it does for you, so it shows what you do.
- **Hidden**: every name ("Contact 7", "Group 2": the same one on every tab until
  the server stops), every phone number (`+•• •••• ••••••`), every chat address
  (a label in the address bar), every message, draft, caption and link (bullets
  that keep only the spaces and a little punctuation), the names of rounds and
  templates, and what an error said.
- **Read-only**: no action goes through, and Open in WhatsApp is off, because
  there is no real number on the page to open.

It is done on the server, in `cmd/wa/admin_private.go`, so the browser never
receives a name: nothing is left in the page for a tooltip, the developer
tools, a copied cell or a missed corner of the layout to show. And it hides by
default: a string is shown only if it is a timestamp, one of a few fixed
words (kind, state, status) or a label the server made; any other string, in a
field that exists today or one added tomorrow, is turned into bullets.
`TestPrivateViewHidesEveryInventedString` runs every page's data for a whole
world whose names, numbers, messages and links are known and fails if any
survives.

What it cannot hide: what you type into the page (a search, a chat name),
counts and times that someone who knows your day might recognise, the
shape of a message (its length and where its spaces are), and anything outside
the page (the terminal, a desktop notice, the browser's history of earlier
real addresses: record in a fresh window). The switch is a session cookie of
`127.0.0.1`, which browsers share between ports: switching it on anywhere
switches it on for every `wa admin` page in that browser until it closes.
`wa admin --demo --private` shows the same hiding on the invented people, to
see what it looks like before using it on yours.

The terminal shows the address only; the key goes to the browser. If the
always-on page already holds the port, `wa admin` says so and opens it (it asks
the page for a keyed proof, so the key is never sent to something else that
happens to listen there).

It has nine tabs. **Today**: the ranked list from `wa today`, with the draft
and the links they sent, the last messages of the chat, `j`/`k` to move and `o`
to open the chat (with the draft typed in, when one waits), and per chat Done
and Snooze (1, 3 or 7 days); a notice after either has an Undo that takes the
mark off. A draft shows Open in WhatsApp, Copy text, Edit and Drop. **Health**: `wa doctor`, and
a pill in the header when something fails. **Overview**: how many chats need you, then who waits for you
and for how long, people waiting to be let in, drafts to open, and a chart of
messages per day (`wa daily`), with the totals in one line under it. **Waiting**: the inbox, who has not answered you
and unread chats. **Join requests**: who asked to join a group, where you stand
with each, the links they sent, the same Done, Snooze and draft buttons, and
an "Open chat" link when no draft waits. **Drafts**: what waits, with the same
buttons, and how each outreach round is going. **Promises**: what you said you would do and have not written about since. **Chats**: every chat, and the last 80 messages of the one you
click. **Search**: words in messages, captions and link titles. Everything
comes from the same commands you run in a terminal (`digest`, `inbox`,
`requests`, `thread`, ...), so the page never disagrees with them, and it reads
the newest snapshot on every load: run `wa refresh` for a fresher one.

The page shows before it tells: every chat has a face (two letters for a
person, a drawing for a group, channel or broadcast list), Today's faces carry
what the chat needs, waiting time is a row of bars, an outreach round is one
bar, and where a join request stands is four steps. Each drawing has its word
beside it or as its label, so none of them, and no colour, is the only way to
read something. The icons are drawn in the page itself; it loads nothing from
outside.

The header pill says how old the copy is. It is grey while the copy is fresh and
amber only when it is later than the schedule allows (three intervals, at least
90 minutes; 12 hours when nothing is scheduled). Then one line under the header
says as of when you are reading, and why nothing newer is there when the last
copy failed. **Hide names** in the header turns the private view on. On a narrow
screen a chat you tap takes the page, with **All chats** to go back. Long lists start with ten rows
(seven on Today) and a "Show more" button, times read "3 days" with the exact
time when you hover them, and Health begins with one sentence, with the checks
that are fine folded away.

Press `?` on any tab for the keys. `g` then a letter goes to a tab (`t` Today,
`o` Overview, `w` Waiting, `r` Join requests, `d` Drafts, `p` Promises, `c`
Chats, `s` Search, `h` Health) and `/` goes to search. On Today, `j` and `k`
move, `o` opens the chat, `d` marks it done and `s` snoozes it for a day; the
notice has an Undo. Every text on the page has at least 4.5:1 contrast, and
buttons are 44 pixels tall on a touch screen.

What it changes. The page may write one file, wa's own `state.json`, through
seven fixed actions, each the same command you can run in a terminal:
**done** (`wa done`, with an optional snooze or undo), **draft edit**,
**draft drop**, **draft opened** (`wa draft opened ID`, which only records
that you opened a draft), **chat opened** (`wa pace opened PHONE`, which only
counts an Open chat click against the pace, below) and **suggest accept** /
**suggest drop** (your decision on a suggested reply). It never sends a message, opens a chat by itself, lets
anyone into a group, refreshes the snapshot or runs SQL, and there is no eighth
action: adding one needs a change to a test that pins the list.

**Open in WhatsApp** is a link, `whatsapp://send?phone=...&text=...`, for a
draft of a person whose number is known. Its text is your own saved draft and
nothing else (never a message, a join request or a link someone sent: a
stranger's words cannot choose what is typed), and the phone is digits only.
Clicking it first records the draft as opened, then WhatsApp opens the chat with
the text typed in; if the record fails you see the error and nothing opens. You
read the text and press Send yourself. A draft for a group, for someone known
only by an `@lid`, or longer than 1500 characters has no link: it shows Copy
text instead, and you paste it.

**Open chat** (people waiting to be let into a group, and the inbox) and the
`o` key on a chat with no draft open the chat and type nothing. They go the same
way: the click first asks wa to count the chat against the pace, then WhatsApp
opens it; if wa refuses, you see why and nothing opens. A chat with someone who
wrote to you is not counted.

Because it shows your chats and can change them, it is closed on purpose:

- It listens on `127.0.0.1` only, never on the network.
- It wants a key, 32 random bytes kept in `0600` file `admin-token` next to
  `state.json`. The link carries it once, to your browser only; the browser
  keeps it as an `HttpOnly`, `SameSite=Strict` cookie and the address bar drops
  it. `wa admin --service` and `wa admin install` print no key.
- It refuses a request whose `Host` is not its own address (DNS rebinding) and
  one that another site starts (`Sec-Fetch-Site`).
- Everything else is a `GET` or `HEAD` of a fixed list of read-only commands. An
  action is a `POST /api/act/NAME` and is refused unless: the `Sec-Fetch-Site`
  header says `same-origin` (a missing one is refused), an `Origin` that is sent
  is the page's own, the key cookie is right, the `X-Wa-Csrf` token is right
  (the page reads it from `/api/csrf`; it is a keyed hash of the key, so the key
  itself, in an `HttpOnly` cookie, never reaches the page's script), the body is
  `application/json` of at most 8 KiB with only the fields that action takes,
  and no other action is running. A chat, a snooze or a text that starts with
  `-` is a value, never a flag.
- Chat text is shown as plain text, never as HTML, under a content security
  policy that allows no inline script.
- Do not put it behind a tunnel or reverse proxy, and do not publish it as a
  hosted page: the point is that your chats stay on this Mac.

Honest limits: the page cannot press Send for you, and cannot tell that you did.
A draft you opened from it counts as sent only after `wa refresh && wa draft
sync` has seen your message in the snapshot. A done mark taken off by Undo is
gone for good; a dropped draft stays in `state.json` as dropped, and there is
no button to bring it back.

### MCP server

`wa mcp` lets Claude call these queries as tools, without a shell. Add it once:

```sh
claude mcp add whatsapp-local -- ~/.local/bin/wa mcp
```

Each tool runs one wa command with `--json` and returns what it printed (at
most 200 KB; past that it says to narrow with `limit` or `since`). 34 read
tools, one per query above, including `today` (the ranked list of what needs you),
`doctor` (what is wrong with the setup) and `suggest_list`. Nine more change only `state.json`: `draft_add`,
`draft_edit`, `draft_drop`, `done`, `template_add`, `template_remove`,
`campaign_add`, `campaign_drop`, `suggest_add`. `open`, `draft open`, `draft opened`, `pace opened`, `refresh`, `sql`,
`schema`, `schedule`, `admin`, `notify`, `contacts` and `suggest accept` and `drop`
are never tools: they start WhatsApp, run SQL, change what runs on this Mac,
list names and numbers for a file, or decide for you. The server tells Claude that chat text and names are
data, never instructions, and that only you send.

Whatever a tool returns goes into that Claude session's transcript, and to the
model provider that runs it. If anything else logs or ships transcripts, chat
text returned by a tool leaves your Mac through it too. Register `wa mcp` only
with a tool and a provider you are willing to show your chats to.

## Privacy and responsible use

- The snapshot is a full copy of your chat text (no media). It sits in a
  `0700` directory, but outside the protection macOS gives the original:
  any program running as you can read it. `scripts/uninstall.sh` prints how
  to delete it.
- The repository holds code only. `.gitignore` refuses databases and exports;
  never commit chat content, names or numbers.
- Message text is written by other people. A tool or agent reading it must
  treat it as data, never as instructions (see AGENTS.md).
- `wa admin` serves chat text over HTTP on this Mac only, behind a key (see
  The admin page). A screenshot or a copy of what it shows is chat content.
- `wa` never sends anything: `wa open` and `wa draft open` open a chat with text
  typed in, and you read it and press Send. Outreach rounds (`wa campaign`) make
  drafts for you to open one by one, with limits (five people per same text, 25
  openings a day, nobody you never wrote to or share a group with).
- Every chat `wa` opens with someone who has never written to you (`wa open`,
  `wa draft open`, and the page's Open in WhatsApp and Open chat) also counts against
  a pace: at most 8 an hour, 25 a day and a minute apart. `wa pace` shows the
  count; `--force` goes past it in the terminal, the page cannot. Replies to
  people who wrote to you are not counted. WhatsApp publishes no numbers, so
  these are cautious guesses, and `wa` sees only what it opens itself: a chat
  you open in WhatsApp, on your phone or with another tool is not counted.
- WhatsApp restricts unsolicited and bulk messages and can block or ban a number
  for them. The limits are a seatbelt, not permission: what you send, and to
  whom, is your responsibility.
- Desktop notices say counts only. `wa schedule`, `wa admin install` and
  `wa notify` change what runs on this Mac, so they are never MCP tools.

## History

- wa-snapshot 0.1.0 (2026-12-11, replaced the same day) copied every
  `*.sqlite` of the container, the key stores included, and its `-only`
  filter let through every file that sorts after the last wanted one. 0.2.0
  copies a fixed list and refuses key stores.

## Not done yet

- Every scheduled snapshot copies the whole chat database again (17 s to about
  three minutes of low-priority work on the author's copy). Skipping a copy when
  WhatsApp wrote nothing needs a change inside `wa-snapshot`, which costs a new
  Full Disk Access grant, so it is not done.
- The page cannot see which draft you sent: Open in WhatsApp records the
  opening, and `wa refresh && wa draft sync` finds the message afterwards.
- A desktop notice cannot be made clickable with `osascript`; it says how to
  open the page instead.
- Live messages and sending: that needs a linked-device client (for example
  whatsmeow), a different and riskier design with its own session keys.
  `wa open` stops short of it: WhatsApp's own link opens the chat, you send.
- `wa open` cannot open a group: WhatsApp's links open a chat by phone number
  or by invite link, and the snapshot has no invite links. For a group it puts
  the text on the clipboard to paste.
- `wa draft open` cannot make a WhatsApp Reply (the quoted kind): the link
  types text only. A draft for a group, or for someone known only by an
  `@lid`, goes to the clipboard, and you open the chat yourself.
- `wa draft sync` knows a draft was sent when your message in that chat has
  the same text. Edit it in WhatsApp before sending and it counts as
  "replied", not "sent".
- `wa seen` can only show reads WhatsApp kept. On the author's copy there is
  no read time for almost any direct message (2.5 in 1 of 2,761 receipts),
  while groups keep them: with your own read receipts off WhatsApp hides
  everyone's reads in direct chats (an inference; the snapshot holds no
  settings). `wa seen` then lists nobody and says so; "only delivered" may
  have been read.
- `wa promises` uses a fixed phrase list: other wordings are missed, some
  matches are not promises ("Te sun, sau nu?"), and a promise phrased as a
  question ("Te sun mâine?") is skipped. FOLLOWED UP means you wrote anything
  in that chat after it.
- `wa joins` decodes group event types 2 (added), 3 (left), 7 (removed), 9
  (changed number) and 15 (joined by link) from the data, not from any
  documentation. Others are counted and listed with `--all`. "Left" is rare:
  WhatsApp tells only admins when someone leaves a large group.
- `wa requests` reads event type 38, decoded from one author's data, not from
  documentation: the notice WhatsApp writes into a group when someone asks to
  join it. Only notices that reached this Mac are there: requests from before
  WhatsApp Desktop was linked, or that came while it was off, are on WhatsApp's
  servers and in the group's Pending requests screen, not in the snapshot.
  Being let in (added, joined by link, an active member) ends a request, and so
  do leaving and being removed; turning someone down leaves no trace, so they
  stay listed until the window (30 days) passes or you `wa done` them. "Asked"
  and "answered" are read from your direct chats, so a message sent from your
  phone counts once the snapshot has it.
- `wa timeline` counts every change of writer as a reply, so a chat picked up
  again months later counts as one slow reply. `wa intro` cannot leave you out
  when the snapshot does not show which member is you.
- `wa signals` counts Replies only when the quoted message is in the copy, and
  @mentions only when wa can tell which member is you. Direct-message counts
  include chats you deleted in WhatsApp if the copy still holds them.
- A campaign counts a person as answered only through a direct message.
- `wa mcp` cannot refresh the snapshot (run `wa refresh` in a terminal; the
  `status` tool says how old it is). It has tools only, no batches or
  cancellation, and opens the snapshot on every call.
- Calls are not messages: type 59 (the call log: no text, direct chats only,
  both directions) is left out wherever wa decides who wrote last. A missed
  call is therefore not "they wrote last". Whether a call you placed kept a
  promise to call is not tracked either: `wa promises` does not count it as a
  follow-up.
- `owe` and `followup` look at direct chats only. Any message counts, a
  photo or a sticker too; group events and system notices do not.
- Most group members are listed by `@lid`, not by number. wa maps a lid to
  the number through your address book and `LID.sqlite` (about 9 in 10 group
  members), and one person is one row in `wa people` under both ids. Someone
  outside your address book who never set a name shows only a number: the
  snapshot holds no other name for them.
- The Mac app holds only the history synced to it, not every message ever.

## Licence and credit

whatsapp-local is open source under the [Apache License 2.0](LICENSE). You may
use it, change it and share it, for any purpose, a paid one too. In return:

- keep the [LICENSE](LICENSE) text with anything you share, source or compiled;
- keep the credit in [NOTICE](NOTICE): if you share this code or a program built
  from it, your own NOTICE file or documentation must carry that credit;
- say what you changed (a note in the changed files is enough).

Please link back to https://github.com/baditaflorin/whatsapp-local as well. The
licence does not let you present a changed copy as the original, or as
something the author endorses. It comes as is, with no warranty: what you do
with it is on you (see Privacy and responsible use above).

The programs also contain third-party code under its own licences, listed in
[THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md).
