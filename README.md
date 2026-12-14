# Arbit launcher

Download the latest build for your OS from the [Releases](../../releases/latest) page.

Visit [agent.arbitapi.com](agent.arbitapi.com) to get your agent pairing code and to learn more.

Lets the Arbit browser agent drive Chrome on your own computer (your IP, your screen). It opens a **separate Chrome
profile** (never your main one), listens for DevTools on `127.0.0.1` only, and dials out to the server over one
websocket, so no inbound port or firewall change is needed.

## Run

1. Get the binary for your OS (below).
2. In the Arbit web page click **Pair** (next to Browser) to get a one-time code, then run `./arbit-launcher` and enter
   it (or `./arbit-launcher --pair K7QX-92MD`). The launcher gets a token that only opens the tunnel; your API key
   never leaves the browser. The token is saved in the OS config folder (mode 0600) and can be revoked with
   `DELETE /api/pair`. Pairing needs the server's database; without it, use `./arbit-launcher --key <key>` (the first
   run also accepts a pasted key).
3. In the Arbit web UI choose **Browser: My computer** and run a task. The terminal shows `connected`, `browser open`
   and `task running: <task text>` for each task.
4. Ctrl+C closes Chrome and the tunnel. Closing the Chrome window ends the launcher.

Flags: `--pair`, `--key`, `--server` (default `https://agent.arbitapi.com`; `ws://localhost:8080` for a local server),
`--chrome <path>`, `--profile <dir>`, `--forget` (delete the saved key).
Chrome, Edge or Chromium is found automatically (standard install folders; `PATH` on Linux).

Config and profile live in: Windows `%AppData%\arbit-launcher`, macOS `~/Library/Application Support/arbit-launcher`,
Linux `~/.config/arbit-launcher`.

## Build (Go 1.22+, no cgo)

```sh
go test ./...
GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build -ldflags="-s -w" -o dist/arbit-launcher-windows-amd64.exe .
GOOS=darwin  GOARCH=arm64 CGO_ENABLED=0 go build -ldflags="-s -w" -o dist/arbit-launcher-darwin-arm64 .
GOOS=darwin  GOARCH=amd64 CGO_ENABLED=0 go build -ldflags="-s -w" -o dist/arbit-launcher-darwin-amd64 .
GOOS=linux   GOARCH=amd64 CGO_ENABLED=0 go build -ldflags="-s -w" -o dist/arbit-launcher-linux-amd64 .
```

macOS: unsigned binaries are quarantined; run `xattr -d com.apple.quarantine arbit-launcher-darwin-*` once, and `chmod +x` the file.
Windows: SmartScreen may warn about an unsigned binary.

## Protocol

One websocket to `wss://<server>/api/relay` (`Authorization: Bearer <launcher token or key>`). Frames are JSON
`{conn, op, path, data, b, status}`: `http` (GET `/json/*` on the local Chrome, body in `data`), `open` / `msg` /
`close` (a websocket to `/devtools/*`, `b` marks base64 binary), `task` (server announces a task text). Any other path
is refused. CDP traffic and the key are never logged.
