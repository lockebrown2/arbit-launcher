#!/bin/bash
# Installs the app from dist/ on this Mac, opens it like a double-click, and waits for the launcher in Terminal.
set -eu
uname -m
(cd dist && shasum -a 256 *.zip > SHA256SUMS && cat SHA256SUMS)
export ARBIT_DOWNLOAD="file://$PWD/dist"
ARBIT_NO_OPEN=1 sh install.sh
exe="/Applications/Arbit Launcher.app/Contents/MacOS/arbit-launcher"
"$exe" --forget
env -u TERM sh < install.sh # again, as an update, through a pipe; this one opens it
for i in $(seq 30); do
  if ps -axo tty,command | grep "^ttys.*$exe"; then exit 0; fi
  sleep 1
done
echo "the launcher did not start in Terminal"; ps -axo tty,command | grep -i -e arbit -e Terminal; exit 1
