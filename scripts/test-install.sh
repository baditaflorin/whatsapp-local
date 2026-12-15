#!/bin/sh
# Runs install.sh and uninstall.sh against a throwaway HOME, with stand-ins for
# launchctl, open, wa and wa-snapshot, and checks that an upgrade keeps the
# timer `wa schedule on` set. It never touches your real HOME, agents or chats.
# macOS only (install.sh is).
set -eu
[ "$(uname -s)" = Darwin ] || { echo "test-install.sh: macOS only, skipped"; exit 0; }
src=$(cd "$(dirname "$0")/.." && pwd)
case "$(uname -m)" in
arm64 | aarch64) arch=arm64 ;;
*) arch=amd64 ;;
esac

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
mkdir -p "$tmp/repo/scripts" "$tmp/repo/launchd" "$tmp/repo/dist/darwin-$arch" "$tmp/home" "$tmp/stubs"
cp "$src"/scripts/install.sh "$src"/scripts/uninstall.sh "$tmp/repo/scripts/"
cp "$src"/launchd/*.plist "$tmp/repo/launchd/"

# Stand-ins: they only record what they were asked to do.
printf '#!/bin/sh\necho "launchctl $*" >>"$STUB_LOG"\n' >"$tmp/stubs/launchctl"
printf '#!/bin/sh\necho "open $*" >>"$STUB_LOG"\n' >"$tmp/stubs/open"
printf '#!/bin/sh\necho "wa $*" >>"$STUB_LOG"\n' >"$tmp/repo/dist/darwin-$arch/wa"
printf '#!/bin/sh\n[ "${1:-}" = -version ] && echo 0.0.0-test\nexit 0\n' >"$tmp/repo/dist/darwin-$arch/wa-snapshot"
chmod +x "$tmp"/stubs/* "$tmp/repo/dist/darwin-$arch"/*

export HOME="$tmp/home" STUB_LOG="$tmp/log" PATH="$tmp/stubs:$PATH"
: >"$STUB_LOG"
plist="$HOME/Library/LaunchAgents/com.baditaflorin.whatsapp-local.snapshot.plist"
fail() { echo "FAIL: $*" >&2; echo "--- stub log" >&2; cat "$STUB_LOG" >&2; exit 1; }
# plutil reads the real keys only: the template keeps an example StartInterval
# inside an XML comment, which a text search would find.
has_timer() { plutil -extract StartInterval raw -o - "$plist" >/dev/null 2>&1; }

# 1. A first install: no timer, the agent is loaded, the access steps are shown.
out=$(sh "$tmp/repo/scripts/install.sh") || fail "first install exited non-zero"
[ -f "$plist" ] || fail "no plist installed"
has_timer && fail "a first install must have no timer"
plutil -lint "$plist" >/dev/null || fail "installed plist is not valid"
grep -q "launchctl bootstrap" "$STUB_LOG" || fail "agent was not loaded"
echo "$out" | grep -q "Full Disk Access" || fail "first install must explain Full Disk Access"
grep -q "schedule on" "$STUB_LOG" && fail "a first install must not turn a schedule on"

# 2. The person turns the schedule on (as `wa schedule on` does: it edits the plist) ...
awk '/<\/dict>/ && !done { print "\t<key>StartInterval</key>"; print "\t<integer>1800</integer>"; done = 1 } { print }' "$plist" >"$plist.new"
mv "$plist.new" "$plist"
plutil -lint "$plist" >/dev/null || fail "test setup wrote a bad plist"
has_timer || fail "test setup did not add the timer"
: >"$STUB_LOG"

# 3. ... and upgrades: same wa-snapshot version, so no new grant, and the timer comes back.
out=$(sh "$tmp/repo/scripts/install.sh") || fail "upgrade exited non-zero"
has_timer && fail "the stand-in wa does not edit the plist, so the file must be the fresh template here"
grep -q "wa schedule on --every 30m" "$STUB_LOG" || fail "upgrade did not ask wa to put the 30m timer back"
echo "$out" | grep -q "your timer is kept" || fail "upgrade did not say the timer was kept"
echo "$out" | grep -q "Full Disk Access" && fail "an upgrade with the same wa-snapshot must not ask for a new grant"

# 4. Uninstall removes the agent and both programs and says where the data is.
mkdir -p "$HOME/.local/bin"
out=$(sh "$tmp/repo/scripts/uninstall.sh") || fail "uninstall exited non-zero"
[ ! -e "$plist" ] || fail "uninstall left the plist"
[ ! -e "$HOME/.local/bin/wa" ] && [ ! -e "$HOME/.local/bin/wa-snapshot" ] || fail "uninstall left a program"
grep -q "wa admin uninstall" "$STUB_LOG" || fail "uninstall did not take the always-on page off"
echo "$out" | grep -q "rm -rf" || fail "uninstall did not say how to delete the data"

echo "ok: install, upgrade (timer kept) and uninstall behave"
