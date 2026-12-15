#!/bin/sh
# Unloads both agents (the snapshot job and, if you turned it on, the always-on
# page) and removes the binaries. Leaves the snapshot, which holds copies of
# your chats: the last lines say how to delete it.
set -eu
label=com.baditaflorin.whatsapp-local.snapshot
bin="$HOME/.local/bin"
if [ -x "$bin/wa" ]; then
	"$bin/wa" admin uninstall >/dev/null 2>&1 || true
fi
launchctl bootout "gui/$(id -u)/$label" 2>/dev/null || true
rm -f "$HOME/Library/LaunchAgents/$label.plist" "$bin/wa" "$bin/wa-snapshot"
echo "removed the agents and the binaries."
echo "also remove wa-snapshot from System Settings > Privacy & Security > Full Disk Access."
echo "the snapshot, your drafts and the page key are still in: $HOME/Library/Application Support/whatsapp-local"
echo "  delete them with: rm -rf \"$HOME/Library/Application Support/whatsapp-local\""
