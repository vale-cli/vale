package lint

import "sync"

// limited is a WaitGroup that runs at most n at a time: Add waits for a
// free slot.
type limited struct {
	wg    sync.WaitGroup
	slots chan struct{}
}

func newLimited(n int) *limited {
	return &limited{slots: make(chan struct{}, n)}
}

func (l *limited) Add() {
	l.slots <- struct{}{}
	l.wg.Add(1)
}

func (l *limited) Done() {
	<-l.slots
	l.wg.Done()
}

func (l *limited) Wait() { l.wg.Wait() }
