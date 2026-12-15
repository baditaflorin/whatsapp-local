#!/bin/sh
# Installs wa and wa-snapshot from dist/ into ~/.local/bin and loads the
# launchd agent that runs wa-snapshot when `wa refresh` asks for it. Run it
# after `make build` (or from an unpacked release), and again to upgrade.
set -eu
here=$(cd "$(dirname "$0")/.." && pwd)
case "$(uname -m)" in
arm64 | aarch64) arch=arm64 ;;
*) arch=amd64 ;;
esac
dist="$here/dist/darwin-$arch"
bin="$HOME/.local/bin"
logs="$HOME/Library/Logs/whatsapp-local"
label=com.baditaflorin.whatsapp-local.snapshot
adminlabel=com.baditaflorin.whatsapp-local.admin
plist="$HOME/Library/LaunchAgents/$label.plist"
domain="gui/$(id -u)"

[ "$(uname -s)" = Darwin ] || { echo "install.sh: macOS only" >&2; exit 1; }
for f in wa wa-snapshot; do
	[ -x "$dist/$f" ] || { echo "install.sh: $dist/$f is missing: run make build first" >&2; exit 1; }
done
mkdir -p "$bin" "$logs" "$HOME/Library/LaunchAgents"

# `wa schedule on` adds a StartInterval to the installed copy of the plist.
# Replacing the file below would drop it, so read it first and put it back.
every=""
if [ -f "$plist" ]; then
	secs=$(plutil -extract StartInterval raw -o - "$plist" 2>/dev/null || true)
	case "$secs" in
	'' | *[!0-9]*) ;;
	*)
		if [ "$secs" -ge 60 ] && [ $((secs % 60)) -eq 0 ]; then
			every="$((secs / 60))m"
		fi
		;;
	esac
fi

install -m 0755 "$dist/wa" "$bin/wa"

# Replacing wa-snapshot voids its Full Disk Access grant, so only replace it
# when its hand-set version changed.
new_snapshot=yes
if [ -x "$bin/wa-snapshot" ] && [ "$("$bin/wa-snapshot" -version)" = "$("$dist/wa-snapshot" -version)" ]; then
	new_snapshot=no
else
	install -m 0755 "$dist/wa-snapshot" "$bin/wa-snapshot"
fi

sed -e "s|__BIN__|$bin|g" -e "s|__LOGS__|$logs|g" "$here/launchd/$label.plist" >"$plist.tmp"
plutil -lint "$plist.tmp" >/dev/null
mv "$plist.tmp" "$plist"
launchctl bootout "$domain/$label" 2>/dev/null || true
launchctl bootstrap "$domain" "$plist"
if [ -n "$every" ]; then
	"$bin/wa" schedule on --every "$every" >/dev/null ||
		echo "install.sh: could not put the $every timer back: run wa schedule on --every $every" >&2
fi

echo "installed $bin/wa and $bin/wa-snapshot $("$bin/wa-snapshot" -version)"
if [ -n "$every" ]; then
	echo "launchd agent $label loaded; your timer is kept: a snapshot every $every"
else
	echo "launchd agent $label loaded; it runs only when you run: wa refresh"
fi
if [ -f "$HOME/Library/LaunchAgents/$adminlabel.plist" ]; then
	echo "the always-on page keeps running the old wa until you run: wa admin install"
fi
if [ "$new_snapshot" = yes ]; then
	cat <<EOF

wa-snapshot is new or changed: give it Full Disk Access once.
  1. System Settings > Privacy & Security > Full Disk Access (opening it now)
  2. drag wa-snapshot from the Finder window that opens into the list
     (or press +, then Cmd-Shift-G and paste $bin/wa-snapshot), and switch it on
  3. wa refresh && wa groups
Only wa-snapshot gets the access, not Terminal and not any AI tool you use.
EOF
	open "x-apple.systempreferences:com.apple.preference.security?Privacy_AllFiles" || true
	open -R "$bin/wa-snapshot" || true
fi
