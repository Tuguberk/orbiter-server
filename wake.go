package main

import (
	"errors"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"time"
)

// The web process and the worker are separate processes that share SQLite.
// Instead of polling the database every second, each side sleeps and the other
// side pokes it through a named pipe in the data directory:
//
//	wake     web -> worker   a job was queued, the queue was resumed, a user was approved
//	deliver  worker -> web   a job finished and its result e-mail is due
//
// Remote Magma adds two more pipes, see magma.go.
//
// A pipe is not a socket, so the services' address-family restrictions still
// apply. Writing is best effort and never blocks. If a poke is lost, a slow
// fallback poll finds the work anyway.

const (
	fallbackPoll   = 60 * time.Second // default for the worker, see WORKER_POLL_SECONDS
	cleanupEvery   = 5 * time.Minute
	heartbeatEvery = 10 * time.Second
	engineFresh    = 30 // seconds a heartbeat counts as "worker connected"
)

// poke writes one byte to the pipe if somebody is listening.
func poke(dir, name string) {
	if dir == "" {
		return
	}
	f, err := os.OpenFile(filepath.Join(dir, name), os.O_WRONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return // no pipe yet, or nobody is reading it
	}
	f.Write([]byte{1})
	f.Close()
}

// listen creates the pipe if needed and calls fn whenever it is poked. The pipe
// is opened read-write so it never reports end-of-file between writers.
func listen(dir, name string, fn func()) error {
	path := filepath.Join(dir, name)
	if err := syscall.Mkfifo(path, 0660); err != nil && !errors.Is(err, os.ErrExist) {
		return err
	}
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	go func() {
		buf := make([]byte, 64)
		for {
			n, err := f.Read(buf)
			if n > 0 {
				fn()
			}
			if err != nil {
				return
			}
		}
	}()
	return nil
}

// waker lets any number of idle goroutines wait for one event. Take the channel
// with C before looking for work, so a poke that arrives in between is not lost.
type waker struct {
	mu sync.Mutex
	ch chan struct{}
}

func newWaker() *waker { return &waker{ch: make(chan struct{})} }
func (w *waker) C() <-chan struct{} {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.ch
}
func (w *waker) notify() {
	w.mu.Lock()
	close(w.ch)
	w.ch = make(chan struct{})
	w.mu.Unlock()
}

// Web side: poke the worker.
func (a *App) wakeWorker() { poke(a.dir, "wake") }

// Poke the delivery loop of this process (same process: no pipe needed).
func (a *App) kickDeliver() {
	if a.deliverWake != nil {
		a.deliverWake.notify()
	}
}

// Worker side: poke the web process.
func (a *App) wakeDeliver() { poke(a.dir, "deliver") }
