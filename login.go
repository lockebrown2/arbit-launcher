package main

import (
	"context"
	"sync"
)

// Login is the launcher token or API key this launcher signs in with. Pairing again from the control panel replaces it
// while the launcher runs.
type Login struct {
	mu      sync.Mutex
	secret  string
	changed chan struct{} // closed when the secret is replaced
}

func NewLogin(secret string) *Login { return &Login{secret: secret, changed: make(chan struct{})} }

// Get returns the secret and a channel that closes when another one takes its place.
func (l *Login) Get() (string, <-chan struct{}) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.secret, l.changed
}

func (l *Login) Set(secret string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.secret = secret
	close(l.changed)
	l.changed = make(chan struct{})
}

// until is a context that also ends when changed closes.
func until(ctx context.Context, changed <-chan struct{}) (context.Context, context.CancelFunc) {
	c, cancel := context.WithCancel(ctx)
	go func() {
		select {
		case <-changed:
			cancel()
		case <-c.Done():
		}
	}()
	return c, cancel
}
