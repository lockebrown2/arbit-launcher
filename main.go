// arbit-launcher lets the Arbit browser agent drive Chrome on this computer: the Chrome already open, if it has remote
// debugging on, else a separate Chrome profile it starts.
// It dials out to the server, so no inbound port or firewall change is needed.
package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/gorilla/websocket"
)

const defaultServer = "https://agent.arbitapi.com"

type config struct {
	Key    string `json:"key,omitempty"`
	Token  string `json:"token,omitempty"` // from pairing; opens the relay only, not an API key
	Server string `json:"server,omitempty"`
	Asked  bool   `json:"autostart_asked,omitempty"` // the start-at-login suggestion was answered (yes or no)
}

func configDir() (string, error) {
	d, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(d, "arbit-launcher"), nil
}

func loadConfig(dir string) config {
	var c config
	if b, err := os.ReadFile(filepath.Join(dir, "config.json")); err == nil {
		_ = json.Unmarshal(b, &c)
	}
	return c
}

func saveConfig(dir string, c config) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	b, _ := json.Marshal(c)
	p := filepath.Join(dir, "config.json")
	if err := os.WriteFile(p, b, 0o600); err != nil {
		return err
	}
	return os.Chmod(p, 0o600) // WriteFile keeps the mode of an existing file
}

// looksLikeCode reports whether s is a pairing code (XXXX-XXXX) rather than an API key.
func looksLikeCode(s string) bool {
	s = strings.ReplaceAll(strings.TrimSpace(s), "-", "")
	if len(s) != 8 {
		return false
	}
	for _, c := range s {
		if !(c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9') {
			return false
		}
	}
	return true
}

// claimCode trades a pairing code for a launcher token (POST /api/pair/claim).
func claimCode(server, code string) (string, error) {
	base, err := httpBase(server)
	if err != nil {
		return "", err
	}
	body, _ := json.Marshal(map[string]string{"code": code})
	cl := http.Client{Timeout: 15 * time.Second}
	resp, err := cl.Post(base+"/api/pair/claim", "application/json", bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	var out struct {
		Token  string `json:"token"`
		Detail any    `json:"detail"`
	}
	_ = json.NewDecoder(io.LimitReader(resp.Body, 1<<16)).Decode(&out)
	if resp.StatusCode != 200 || out.Token == "" {
		if d, ok := out.Detail.(string); ok && d != "" {
			return "", errors.New(d)
		}
		return "", fmt.Errorf("server answered %s", resp.Status)
	}
	return out.Token, nil
}

// httpBase turns the server address into https://host (or http:// for ws:// and http://).
func httpBase(server string) (string, error) {
	r, err := relayURL(server)
	if err != nil {
		return "", err
	}
	u, _ := url.Parse(r)
	if u.Scheme == "wss" {
		u.Scheme = "https"
	} else {
		u.Scheme = "http"
	}
	u.Path = ""
	return u.String(), nil
}

// relayURL turns https://host or wss://host (with or without a path) into wss://host/api/relay.
func relayURL(server string) (string, error) {
	if !strings.Contains(server, "://") {
		server = "https://" + server
	}
	u, err := url.Parse(server)
	if err != nil || u.Host == "" {
		return "", fmt.Errorf("bad server address %q", server)
	}
	switch u.Scheme {
	case "https", "wss":
		u.Scheme = "wss"
	case "http", "ws":
		u.Scheme = "ws"
	default:
		return "", fmt.Errorf("bad server address %q", server)
	}
	u.Path, u.RawQuery = "/api/relay", ""
	return u.String(), nil
}

// logOut and errOut are the terminal, or a log file in --background mode (no console to read).
var (
	logOut io.Writer = os.Stdout
	errOut io.Writer = os.Stderr
)

func logf(format string, a ...any) {
	fmt.Fprintf(logOut, "%s  %s\n", time.Now().Format("15:04:05"), fmt.Sprintf(format, a...))
}

func main() {
	if openInTerminal() {
		return
	}
	key := flag.String("key", "", "your Arbit agent API key (saved for next time)")
	server := flag.String("server", "", "Arbit server (default "+defaultServer+")")
	chrome := flag.String("chrome", "", "path to Chrome, Edge or Chromium (default: find one)")
	profile := flag.String("profile", "", "profile folder (default: ~/.arbit/chrome-profile)")
	pairCode := flag.String("pair", "", "pairing code shown on the Arbit web page (saved as a token; no API key needed)")
	dedicated := flag.Bool("dedicated", false, "always start the separate Chrome profile, even when your own Chrome has remote debugging on")
	noPanel := flag.Bool("no-panel", false, "do not serve the control panel on 127.0.0.1")
	noOpen := flag.Bool("no-open", false, "do not open the control panel in your browser at start")
	noSide := flag.Bool("no-side-panel", false, "do not put the control panel in the agent Chrome's side panel (open it in your normal browser)")
	background := flag.Bool("background", false, "run quietly (used by start at login): no console window, no panel opened, Chrome minimized, log to a file")
	forget := flag.Bool("forget", false, "delete the saved key or pairing and exit")
	flag.Parse()

	dir, err := configDir()
	if err != nil {
		fatal("no config folder: %v", err)
	}
	if *forget {
		_ = os.Remove(filepath.Join(dir, "config.json"))
		fmt.Println("Saved key deleted.")
		return
	}
	cfg := loadConfig(dir)
	if *background {
		hideConsole()
		if f, err := os.OpenFile(filepath.Join(dir, "launcher.log"), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600); err == nil {
			logOut, errOut = f, f
		}
		chromeExtraArgs = []string{"--start-minimized"}
		*noOpen = true
	}
	if *key != "" {
		cfg.Key, cfg.Token = strings.TrimSpace(*key), "" // the key replaces any saved pairing
		if err := saveConfig(dir, cfg); err != nil {
			fatal("could not save the key: %v", err)
		}
	}
	if *server != "" {
		cfg.Server = *server
	}
	if cfg.Server == "" {
		cfg.Server = defaultServer
	}
	code := strings.TrimSpace(*pairCode)
	if code == "" && cfg.Key == "" && cfg.Token == "" {
		fmt.Print("Enter the pairing code from the Arbit web page (or paste your API key): ")
		line, _ := bufio.NewReader(os.Stdin).ReadString('\n')
		line = strings.TrimSpace(line)
		if line == "" {
			fatal("nothing entered")
		}
		if looksLikeCode(line) {
			code = line
		} else {
			cfg.Key = line
		}
	}
	if code != "" {
		tok, err := claimCode(cfg.Server, code)
		if err != nil {
			fatal("pairing failed: %v", err)
		}
		cfg.Token, cfg.Key = tok, "" // the token replaces any saved key
		logf("paired")
	}
	if code != "" || cfg.Key != "" {
		if err := saveConfig(dir, cfg); err != nil {
			fatal("could not save the pairing: %v", err)
		}
		logf("saved in %s", dir)
	}
	secret := cfg.Token
	if secret == "" {
		secret = cfg.Key
	}
	endpoint, err := relayURL(cfg.Server)
	if err != nil {
		fatal("%v", err)
	}

	var br *Browser
	mode := "attached"
	if !*dedicated && *profile == "" {
		br = attachExisting(debugPort, userDataDirs())
	}
	if br == nil {
		mode = "dedicated"
		br = startDedicated(*chrome, *profile, dir)
	}
	on := autostartEnabled()
	state.set(func(s *State) {
		s.Browser, s.Mode, s.Server, s.Paired, s.Autostart, s.Asked = true, mode, cfg.Server, cfg.Token != "", on, cfg.Asked || on
	})
	login := NewLogin(secret)
	var link string
	var cfgMu sync.Mutex
	pairAgain := func(code string) error {
		cfgMu.Lock()
		defer cfgMu.Unlock()
		tok, err := claimCode(cfg.Server, code)
		if err != nil {
			return err
		}
		cfg.Token, cfg.Key = tok, ""
		if err := saveConfig(dir, cfg); err != nil {
			return fmt.Errorf("could not save the pairing: %v", err)
		}
		logf("paired again")
		state.set(func(s *State) { s.Paired, s.Rejected, s.Message = true, false, "" })
		login.Set(tok)
		return nil
	}
	setAuto := func(on bool) error {
		cfgMu.Lock()
		defer cfgMu.Unlock()
		if err := setAutostart(on); err != nil {
			return err
		}
		cfg.Asked = true
		_ = saveConfig(dir, cfg)
		state.set(func(s *State) { s.Autostart, s.Asked = on, true })
		return nil
	}
	if !*noPanel {
		p, err := NewPanel(cfg.Server, login, state)
		if err != nil {
			fatal("control panel: %v", err)
		}
		p.SetAutostart, p.Pair = setAuto, pairAgain
		link, err = p.Start(47821)
		if err != nil {
			fatal("control panel: %v", err)
		}
		logf("control panel: %s", link)
		inSide := false
		if !*noSide {
			if err := sidePanel(br, filepath.Join(dir, "extension"), p); err != nil {
				logf("side panel not available (%v); using the browser tab instead", err)
			} else {
				inSide = true
				logf("control panel open in the Chrome side panel (reopen it with the Arbit toolbar button or Alt+Shift+A)")
			}
		}
		if !*noOpen && !inSide {
			_ = openURL(link)
		}
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go func() {
		select {
		case <-br.Done:
			state.set(func(s *State) { s.Browser = false })
			logf("browser closed")
			stop()
		case <-ctx.Done():
		}
	}()

	go runTray(ctx, stop, link, setAuto)

	err = runTunnel(ctx, endpoint, login, br, !*noPanel)
	if br.Attached {
		logf("disconnecting from your Chrome (it stays open)")
	} else {
		logf("closing the browser")
	}
	br.Close()
	if err != nil {
		fatal("%v", err)
	}
}

// startDedicated starts Chrome with the launcher's separate profile.
func startDedicated(path, prof, dir string) *Browser {
	var err error
	if path == "" {
		if path, err = findChrome(); err != nil {
			fatal("%v", err)
		}
	}
	if prof == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			fatal("no home folder: %v", err)
		}
		prof = defaultProfile(home, filepath.Join(dir, "arbit-agent-profile"))
	}
	if br := reuseChrome(prof); br != nil {
		logf("using the Arbit Chrome that was still open (dedicated profile: %s)", prof)
		return br
	}
	br, err := startChrome(path, prof, 0)
	if err != nil {
		fatal("%v", err)
	}
	logf("browser open (dedicated profile: %s)", prof)
	if !isGoogleChrome(path) {
		logf("note: %s is not Google Chrome; Google sign-in may say \"This browser or app may not be secure\". Install Google Chrome for Google accounts.", path)
	}
	return br
}

func fatal(format string, a ...any) {
	fmt.Fprintf(errOut, "arbit-launcher: "+format+"\n", a...)
	os.Exit(1)
}

// runTunnel keeps one websocket to the server until ctx ends, reconnecting with backoff, and at once after pairing
// again. With canPair (there is a control panel) a refused login waits for that; without, it ends the launcher.
// What the server has open in the browser stays open meanwhile (session.go), but not past a new login.
func runTunnel(ctx context.Context, endpoint string, login *Login, br *Browser, canPair bool) error {
	backoff := time.Second
	var held *session
	end := func() {
		if held != nil {
			held.end()
			held = nil
		}
	}
	defer func() { end() }()
	for ctx.Err() == nil {
		started := time.Now()
		key, changed := login.Get()
		c, cancel := until(ctx, changed)
		err := tunnelOnce(c, endpoint, key, br, &held)
		replaced := c.Err() != nil
		cancel()
		if ctx.Err() != nil {
			return nil
		}
		if replaced {
			end()
			backoff = time.Second
			continue
		}
		if errors.Is(err, errRefused) && canPair {
			end()
			logf("%v", err)
			state.set(func(s *State) { s.Connected, s.Rejected, s.Message = false, true, "not signed in: pair again" })
			select {
			case <-ctx.Done():
				return nil
			case <-changed:
			}
			continue
		}
		var fe fatalErr
		if errors.As(err, &fe) {
			return fe
		}
		if time.Since(started) > time.Minute {
			backoff = time.Second
		}
		if held != nil && backoff > 3*time.Second { // a task may be waiting for this
			if _, _, ok := held.resume(); ok {
				backoff = 3 * time.Second
			}
		}
		logf("disconnected (%v); retrying in %s", err, backoff)
		msg := fmt.Sprintf("reconnecting in %s", backoff)
		state.set(func(s *State) { s.Connected, s.Message = false, msg })
		select {
		case <-ctx.Done():
			return nil
		case <-changed:
		case <-time.After(backoff):
		}
		if backoff *= 2; backoff > 30*time.Second {
			backoff = 30 * time.Second
		}
	}
	return nil
}

// state is what the control panel shows about this launcher.
var state = &State{}

type fatalErr string

const errRefused = fatalErr("the server did not accept this launcher's key or pairing (pair again in the control panel, or run with --pair <code> or --key)")

func (e fatalErr) Error() string { return string(e) }

// quietFor is how long a tunnel may bring nothing, not even an answer to a ping, before it counts as dead. Without it a
// laptop that changed networks went on listening to the old connection for minutes.
const quietFor, pingEvery = 30 * time.Second, 10 * time.Second

// tunnelOnce serves one tunnel until it ends. *held is the session of the tunnel before, if any; the server says whether
// it goes on, else a new one takes its place.
func tunnelOnce(ctx context.Context, endpoint, key string, br *Browser, held **session) error {
	h := http.Header{}
	if key != "" {
		h.Set("Authorization", "Bearer "+key)
	}
	onTask := func(text string) { logf("task running: %s", oneLine(text)) }
	if *held == nil {
		*held = newSession(br, onTask)
	}
	id, got, ok := (*held).resume()
	if !ok {
		*held = newSession(br, onTask)
		id, got, _ = (*held).resume()
	}
	h.Set("Arbit-Resume", id)
	h.Set("Arbit-Got", itoa(got))
	d := websocket.Dialer{HandshakeTimeout: 15 * time.Second}
	ws, resp, err := d.DialContext(ctx, endpoint, h)
	if err != nil {
		if resp != nil && (resp.StatusCode == 401 || resp.StatusCode == 403) {
			return errRefused
		}
		return err
	}
	defer ws.Close()
	ws.SetReadLimit(64 << 20)

	var wmu sync.Mutex
	write := func(b []byte) error {
		wmu.Lock()
		defer wmu.Unlock()
		return ws.WriteMessage(websocket.TextMessage, b)
	}
	var plain *Mux // serves a server without sessions; it ends with the tunnel
	defer func() {
		if plain != nil {
			plain.CloseAll()
		} else {
			(*held).pause(holdFor)
		}
	}()
	logf("connected to %s", ws.RemoteAddr())
	state.set(func(s *State) { s.Connected, s.Rejected, s.Message = true, false, "" })
	defer state.set(func(s *State) { s.Connected = false })

	over := make(chan struct{})
	defer close(over)
	alive := func() { _ = ws.SetReadDeadline(time.Now().Add(quietFor)) }
	pongs := false // the first one sets the limit: a server that answers pings
	ws.SetPongHandler(func(string) error { pongs = true; alive(); return nil })
	go func() {
		t := time.NewTicker(pingEvery)
		defer t.Stop()
		for {
			_ = ws.WriteControl(websocket.PingMessage, nil, time.Now().Add(pingEvery))
			select {
			case <-over:
				return
			case <-t.C:
			}
		}
	}()
	go func() { // Ctrl+C: close the tunnel
		select {
		case <-over:
			return
		case <-ctx.Done():
		}
		wmu.Lock()
		_ = ws.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseNormalClosure, "bye"), time.Now().Add(time.Second))
		wmu.Unlock()
		ws.Close()
	}()
	for first := true; ; first = false {
		_, data, err := ws.ReadMessage()
		if err != nil {
			var ce *websocket.CloseError
			if errors.As(err, &ce) {
				switch ce.Code {
				case 4000:
					return fatalErr("another launcher with this key connected; this one is closing")
				case 4401: // also sent when the pairing is revoked
					return errRefused
				}
			}
			return err
		}
		if pongs {
			alive()
		}
		f, err := parseFrame(data)
		if err != nil {
			continue
		}
		if first {
			if f.Op != "hello" { // a server from before sessions: nothing it had open is left
				(*held).end()
				plain = NewMux(br.Port, func(f Frame) error {
					b, err := json.Marshal(f)
					if err != nil {
						return err
					}
					return write(b)
				}, onTask)
				plain.Shared = br.Shared
			} else {
				if f.Status != 200 && got > 0 { // it gave the session up: a new one, under the name it was told
					(*held).end()
					*held = newSession(br, onTask)
					(*held).id = id
				}
				if !(*held).start(f.Seq, write) {
					return errEnded
				}
				if f.Status == 200 {
					logf("going on where the last connection stopped")
				}
				continue
			}
		}
		if plain != nil {
			plain.Handle(f)
		} else if !(*held).take(f) {
			(*held).end()
			return errors.New("the server's messages have a gap")
		}
	}
}

func oneLine(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > 200 {
		return string(r[:200]) + "..."
	}
	return s
}
