package state

import (
	"time"

	"github.com/fsnotify/fsnotify"
)

// Watcher monitors the Store directories via fsnotify and emits coalesced change signals.
type Watcher struct {
	w      *fsnotify.Watcher
	events chan struct{}
	done   chan struct{}
}

// Watch starts watching store's panes and activity directories.
func Watch(store *Store) (*Watcher, error) {
	w, err := fsnotify.NewWatcher()
	if err != nil {
		return nil, err
	}
	if err := w.Add(store.PanesDir()); err != nil {
		_ = w.Close()
		return nil, err
	}
	if err := w.Add(store.ActivityDir()); err != nil {
		_ = w.Close()
		return nil, err
	}
	sw := &Watcher{
		w:      w,
		events: make(chan struct{}, 1),
		done:   make(chan struct{}),
	}
	go sw.loop()
	return sw, nil
}

// Events returns a channel that receives a signal whenever state files change.
func (w *Watcher) Events() <-chan struct{} {
	return w.events
}

// Close stops watching and releases resources.
func (w *Watcher) Close() error {
	close(w.done)
	return w.w.Close()
}

func (w *Watcher) loop() {
	const debounce = 25 * time.Millisecond
	var timer *time.Timer
	var timerCh <-chan time.Time

	emit := func() {
		select {
		case w.events <- struct{}{}:
		default:
		}
	}

	for {
		select {
		case <-w.done:
			if timer != nil {
				timer.Stop()
			}
			return
		case _, ok := <-w.w.Events:
			if !ok {
				return
			}
			if timer == nil {
				timer = time.NewTimer(debounce)
				timerCh = timer.C
			} else {
				timer.Reset(debounce)
			}
		case _, ok := <-w.w.Errors:
			if !ok {
				return
			}
		case <-timerCh:
			timer = nil
			timerCh = nil
			emit()
		}
	}
}
