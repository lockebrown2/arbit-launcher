package main

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"sync"
	"time"
)

// The tunnel to the server drops now and then (Wi-Fi, a sleeping laptop, a proxy). A session outlives it: the browser
// connections it carries stay open, and the next tunnel goes on where the last one stopped. Nothing may get lost or
// happen twice (a click!), so both sides number their frames (Seq), say which they have ("ack"), keep the others, and
// send those again on the next tunnel.
//
//	launcher -> headers Arbit-Resume: <the session's secret>, Arbit-Got: <last seq it has>
//	server   -> {"op":"hello","seq":<last seq it has>,"status":200 go on | 404 start afresh}, before anything else
//
// A server that sends no hello knows nothing of this: its session ends with the tunnel, as it always did.

// holdFor is how long a session waits for the next tunnel. The server gives up earlier (90 s) and then says 404.
const holdFor = 2 * time.Minute

// maxKept is how much unacknowledged data (bytes) a session takes before Send waits.
const maxKept = 32 << 20

var errEnded = errors.New("the session ended")

type kept struct {
	seq int
	raw []byte
}

type session struct {
	id  string
	mux *Mux

	mu    sync.Mutex
	cond  *sync.Cond
	seq   int    // last frame sent
	got   int    // last frame received
	acked int    // last frame acknowledged by us
	out   []kept // sent, not acknowledged by the server yet
	size  int
	pos   int // the next frame to write
	tun   int // counts the tunnels: a writer whose number is not this one stops
	ended bool
	timer *time.Timer
}

func newSession(br *Browser, onTask func(string)) *session {
	id := make([]byte, 24)
	_, _ = rand.Read(id)
	s := &session{id: hex.EncodeToString(id), pos: 1}
	s.cond = sync.NewCond(&s.mu)
	s.mux = NewMux(br.Port, s.send, onTask)
	s.mux.Shared = br.Shared
	return s
}

// send keeps a frame until the server has it. It waits while the server is far behind, as writing to the tunnel would.
func (s *session) send(f Frame) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for s.size > maxKept && !s.ended {
		s.cond.Wait()
	}
	if s.ended {
		return errEnded
	}
	s.seq++
	f.Seq = s.seq
	raw, err := json.Marshal(f)
	if err != nil {
		s.seq--
		return err
	}
	s.out = append(s.out, kept{s.seq, raw})
	s.size += len(raw)
	s.cond.Broadcast()
	return nil
}

// has drops what the server has: every frame up to n. s.mu is held.
func (s *session) has(n int) {
	i := 0
	for i < len(s.out) && s.out[i].seq <= n {
		s.size -= len(s.out[i].raw)
		s.out[i].raw = nil
		i++
	}
	s.out = s.out[i:]
	s.cond.Broadcast()
}

// start goes on over a new tunnel to a server that has every frame up to n; write puts one message on it.
func (s *session) start(n int, write func([]byte) error) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ended {
		return false
	}
	if s.timer != nil {
		s.timer.Stop()
	}
	s.has(n)
	s.pos, s.acked = n+1, s.got
	s.tun++
	go s.write(s.tun, write)
	return true
}

func (s *session) write(tun int, write func([]byte) error) {
	for {
		s.mu.Lock()
		var raw []byte
		for raw == nil {
			if s.ended || s.tun != tun {
				s.mu.Unlock()
				return
			}
			if len(s.out) > 0 && s.pos-s.out[0].seq < len(s.out) {
				raw = s.out[s.pos-s.out[0].seq].raw
				s.pos++
			} else if s.acked < s.got {
				s.acked = s.got
				raw, _ = json.Marshal(Frame{Op: "ack", Seq: s.acked})
			} else {
				s.cond.Wait()
			}
		}
		s.mu.Unlock()
		if write(raw) != nil {
			return // the tunnel's reader ends too
		}
	}
}

// take handles one frame from the server. False: frames are missing, so the session can't go on.
func (s *session) take(f Frame) bool {
	s.mu.Lock()
	if f.Op == "ack" {
		s.has(f.Seq)
		s.mu.Unlock()
		return true
	}
	if f.Seq <= s.got { // sent again, and here already
		s.mu.Unlock()
		return true
	}
	if f.Seq != s.got+1 {
		s.mu.Unlock()
		return false
	}
	s.got = f.Seq
	s.cond.Broadcast()
	s.mu.Unlock()
	s.mux.Handle(f)
	return true
}

// pause is called when the tunnel ended: the session waits for the next one, for holdFor.
func (s *session) pause(hold time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ended {
		return
	}
	s.tun++
	s.cond.Broadcast()
	if s.timer != nil {
		s.timer.Stop()
	}
	s.timer = time.AfterFunc(hold, s.end)
}

// end closes the browser connections the session carries.
func (s *session) end() {
	s.mu.Lock()
	if s.ended {
		s.mu.Unlock()
		return
	}
	s.ended = true
	s.out, s.size = nil, 0
	if s.timer != nil {
		s.timer.Stop()
	}
	s.cond.Broadcast()
	s.mu.Unlock()
	s.mux.CloseAll()
}

// resume is what a new tunnel tells the server about the session.
func (s *session) resume() (id string, got int, ok bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.id, s.got, !s.ended
}
