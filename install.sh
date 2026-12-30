#!/bin/sh
# Installs or updates Arbit Launcher on a Mac, Intel or Apple Silicon:
#   curl -fsSL https://raw.githubusercontent.com/lockebrown2/arbit-launcher/main/install.sh | sh
# ARBIT_DOWNLOAD (where the files are) and ARBIT_NO_OPEN=1 (install only) are for testing.
set -eu

main() {
	zip=Arbit-Launcher-macos.zip
	name="Arbit Launcher.app"
	from=${ARBIT_DOWNLOAD:-https://github.com/lockebrown2/arbit-launcher/releases/latest/download}

	[ "$(uname -s)" = Darwin ] || fail "this installer is for macOS; see https://github.com/lockebrown2/arbit-launcher/releases/latest"

	tmp=$(mktemp -d)
	trap 'rm -rf "${tmp:?}"' EXIT
	echo "Downloading Arbit Launcher..."
	curl -fsSL -o "$tmp/$zip" "$from/$zip" || fail "could not download $from/$zip"
	curl -fsSL -o "$tmp/SHA256SUMS" "$from/SHA256SUMS" || fail "could not download $from/SHA256SUMS"
	want=$(awk -v f="$zip" '$2 == f { print $1 }' "$tmp/SHA256SUMS")
	got=$(shasum -a 256 "$tmp/$zip" | awk '{ print $1 }')
	[ -n "$want" ] && [ "$want" = "$got" ] || fail "the download is damaged (checksum does not match); try again"
	ditto -x -k "$tmp/$zip" "$tmp/app"

	apps=/Applications
	if [ ! -w "$apps" ]; then # not an administrator
		apps="$HOME/Applications"
		mkdir -p "$apps"
	fi
	rm -rf "${apps:?}/${name:?}" # the version before
	ditto "$tmp/app/$name" "$apps/$name"
	echo "Installed: $apps/$name"

	[ -d "/Applications/Google Chrome.app" ] || [ -d "$HOME/Applications/Google Chrome.app" ] ||
		echo "Arbit Launcher works best with Google Chrome: https://www.google.com/chrome/"
	[ -n "${ARBIT_NO_OPEN:-}" ] || open "$apps/$name"
}

fail() {
	echo "Arbit Launcher: $1" >&2
	exit 1
}

main # last, so a download cut short runs nothing
