# Arbit launcher

Lets the Arbit browser agent drive Chrome on your own computer (your IP, your screen). It uses the **Chrome you already
have open**, with your logins, when remote debugging is on in it, and otherwise opens a **separate Chrome profile**. It
talks to Chrome on `127.0.0.1` only and dials out to the server over one websocket, so no inbound port or firewall change
is needed.

## Use your own logged-in Chrome

1. In Chrome (144 or newer), open `chrome://inspect/#remote-debugging` and turn on **Allow remote debugging for this
   browser instance**.
2. Run `arbit-launcher` and click **Allow** when Chrome asks "Allow remote debugging?" (once per launcher start; if you
   do not answer in 2 minutes, or cancel, the launcher opens the separate profile).

The panel header then says `attached to existing Chrome` instead of `dedicated profile`. The agent opens tabs of its own
next to yours and **can use every site you are logged in to**. While it is attached, Chrome itself shows "Chrome is being
controlled by automated test software"; no launcher setting can remove that. Ctrl+C disconnects and leaves your Chrome
open. `--dedicated` always uses the separate profile, as does `--profile`.

The launcher reads the port and websocket path from the `DevToolsActivePort` file in the default user data folder of
Google Chrome, then Chrome Beta, Dev, Canary and Chromium, and last tries `http://127.0.0.1:9222`. The terminal says which
one it attached to, or why it opened the separate profile.

## Use it on a Mac (Intel or Apple Silicon)

The first time:

1. Install [Google Chrome](https://www.google.com/chrome/) if you don't have it.
2. Open **Terminal** (Cmd+Space, type "Terminal", press Enter).
3. Paste this and press Enter:

   ```sh
   curl -fsSL https://raw.githubusercontent.com/lockebrown2/arbit-launcher/main/install.sh | sh
   ```

   It puts **Arbit Launcher** in Applications and opens it in a new Terminal window, which asks for a pairing code.
4. On the Arbit web page, sign in and click **Pair** (next to Browser). Copy the code, paste it into that window and
   press Enter.
5. Chrome opens with the Arbit panel at the side. Type a task there, or choose **Browser: Local Chrome** on the Arbit
   web page.

After that:

- Open **Arbit Launcher** from Applications or Spotlight. It remembers the pairing.
- Keep its Terminal window open while you use it. Press Ctrl+C in it to stop.
- To have it start by itself, turn on **Start at login** in the panel.
- To update, run the command from step 3 again.

By default it uses a separate Chrome profile. To use the Chrome you are logged in to, see
[above](#use-your-own-logged-in-chrome).

The app is not signed with an Apple Developer ID, so macOS blocks a copy downloaded in a web browser. The command above
avoids that. If you downloaded `Arbit-Launcher-macos.zip` yourself, move the app to Applications and run
`xattr -dr com.apple.quarantine "/Applications/Arbit Launcher.app"` once.

## Run

1. Get the launcher: on a Mac, as above; else the binary for your OS from the
   [latest release](https://github.com/lockebrown2/arbit-launcher/releases/latest).
2. In the Arbit web page click **Pair** (next to Browser) to get a one-time code, then run `./arbit-launcher` and enter
   it (or `./arbit-launcher --pair K7QX-92MD`). The launcher gets a token that only opens the tunnel; your API key
   never leaves the browser. The token is saved in the OS config folder (mode 0600) and can be revoked with
   `DELETE /api/pair`. Pairing needs the server's database; without it, use `./arbit-launcher --key <key>` (the first
   run also accepts a pasted key).
3. The launcher opens its **control panel** in the side panel of the Arbit Chrome window, next to the page the agent
   works on. If you close the side panel, reopen it with the Arbit button in the toolbar (under the puzzle icon; pin it
   to keep it visible) or Alt+Shift+A. The same panel is also at `http://127.0.0.1:47821` (link printed in the terminal)
   for your normal browser; the launcher opens it there instead when the side panel cannot be installed (Chrome older
   than about 126, or `--no-side-panel`). You can still start desktop tasks from the Arbit web UI (**Browser: Local
   Chrome**). The terminal shows `connected`, `browser open` and `task running: <task text>` for each task.
4. Ctrl+C closes the tunnel and the Chrome the launcher opened (never your own). Closing the Chrome window ends the launcher.

Flags: `--pair`, `--key`, `--server` (default `https://agent.arbitapi.com`; `ws://localhost:8080` for a local server),
`--chrome <path>`, `--profile <dir>`, `--dedicated` (never attach to your own Chrome), `--forget` (delete the saved key), `--no-open` (don't open the panel), `--no-panel` (no panel), `--no-side-panel` (panel in your normal browser, not in
Chrome's side panel).
Google Chrome is found automatically and preferred over Edge, then Chromium (standard install folders; `PATH` on Linux).
Use Google Chrome for Google accounts: Google's sign-in refuses Chromium and Chrome for Testing ("This browser or app may
not be secure"). The launcher starts Chrome with only `--remote-debugging-port`, `--user-data-dir`, `--no-first-run` and
`--no-default-browser-check` (and `--start-minimized` with `--background`), so `navigator.webdriver` is false without any
script in the pages. The profile folder is kept between runs, so Google logins stay signed in.

The profile is `.arbit/chrome-profile` in your home folder. One from launcher 0.4.0 or older (`arbit-agent-profile` in the
config folder) is moved there on the first run, with its logins.

The config lives in: Windows `%AppData%\arbit-launcher`, macOS `~/Library/Application Support/arbit-launcher`,
Linux `~/.config/arbit-launcher`.

## The control panel

It works like the agent page: attach files, follow-ups, recipes, History, formatted answers, the files the agent made.

- **Browser** says where a task runs. **Local Chrome** (the default each time the panel opens) runs everything on this
  computer, 1 credit per step. **Standard** (1), **Auto** (1, and 4 after a site blocks it) and **Stealth** (4) run in a
  browser on Arbit's servers, which the panel shows live, with **Take control**. They work while your Chrome is closed.
- **Recipes** repeat a task's steps. In Local Chrome a recipe is kept only when you press Save as recipe and runs only from
  its Run button, in the agent's own tab; when the page no longer matches, the agent does the task instead. A task that
  may have typed a password, card number or one-time code can't be saved. Each recipe runs in the browser it was saved in.
- **History** lists what ran in your Chrome or was started from the panel. Clear history deletes only those.
- **Credits** left show at the top, live while a task runs. A launcher without a credit account asks to be paired again, right in the panel.
- **Open agent page** and **Account** open the agent page in your normal browser, without your key in the
  link. Billing and API keys are managed there.

## Build (Go 1.22+, no cgo)

```sh
cd launcher
go test ./...
GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build -ldflags="-s -w" -o dist/arbit-launcher-windows-amd64.exe .
GOOS=darwin  GOARCH=arm64 CGO_ENABLED=0 go build -ldflags="-s -w" -o dist/arbit-launcher-darwin-arm64 .
GOOS=darwin  GOARCH=amd64 CGO_ENABLED=0 go build -ldflags="-s -w" -o dist/arbit-launcher-darwin-amd64 .
GOOS=linux   GOARCH=amd64 CGO_ENABLED=0 go build -ldflags="-s -w" -o dist/arbit-launcher-linux-amd64 .
```

The Mac app: `packaging/macos-app.sh <arm64 binary> <amd64 binary> <version> <out dir>`, on a Mac.
macOS: unsigned binaries downloaded in a browser are quarantined; run `chmod +x` and `xattr -d com.apple.quarantine arbit-launcher-darwin-*` once.
Windows: SmartScreen may warn about an unsigned binary.

## Protocol

One websocket to `wss://<server>/api/relay` (`Authorization: Bearer <launcher token or key>`). Frames are JSON
`{conn, op, path, data, b, status}`: `http` (GET `/json/*` on the local Chrome, body in `data`), `open` / `msg` /
`close` (a websocket to `/devtools/*`, `b` marks base64 binary), `task` (server announces a task text). Any other path
is refused. CDP traffic and the key are never logged.

## Control panel security

The panel listens on 127.0.0.1 only. Each run makes a new secret; the printed link sets it as an HttpOnly, SameSite=Strict
cookie, and every request needs that cookie and the exact `Host: 127.0.0.1:<port>` (so other websites and DNS rebinding
cannot use it). Writes also need an `X-Arbit-Panel` header.
The side panel is a small extension the launcher writes to `extension/` in the config folder each run; its
`config.js` (mode 0600) holds the panel address and this run's secret, which it sends as an `X-Arbit-Panel-Key`
header instead of the cookie. Google Chrome ignores `--load-extension` since version 137, so the launcher installs
it with `Extensions.loadUnpacked` over its DevTools websocket. The relay hides `chrome-extension://` pages
from `/json/list`, so the agent and the live view never treat the panel as a tab. The key or token never reaches the page: the panel proxies
only `/api/tasks*`, `/api/sessions*`, `/api/recipes*`, `/api/batches*` and, read only, `/api/config` and `/api/trial` (credits
left) to the server and adds `Authorization` itself, with `X-Arbit-Client: launcher` so the server knows the panel's tasks.

## Start at login and the tray icon

Start at login is **off by default**. The first time you open the panel it suggests turning it on ("Start at login" /
"Not now"); you can change it any time with the checkbox in the panel header (or the tray menu on Windows). Turning it
on adds one per-user entry that runs `arbit-launcher --background`, no admin rights needed:

| OS | Entry |
|---|---|
| Windows | `HKCU\Software\Microsoft\Windows\CurrentVersion\Run`, value `ArbitLauncher` |
| macOS | `~/Library/LaunchAgents/com.arbit.launcher.plist` |
| Linux | `~/.config/autostart/arbit-launcher.desktop` |

The entry points at the binary where it is now, so put it somewhere permanent first (not Downloads), and turn the
option off and on again if you move it. `--background` hides the console window, does not open the panel, starts
Chrome minimized and writes the log to `launcher.log` in the config folder.

On **Windows** a tray icon (notification area) offers Open panel, the connection status, Start at login and Quit. On
macOS and Linux there is no tray icon yet; use the panel.
