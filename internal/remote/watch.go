package remote

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/fsnotify/fsnotify"
)

// Watcher signals (debounced) whenever telepane's host files or mirrored state change.
// It copes with directories that do not exist yet: until the runtime directory appears
// it only reacts to the creation of the directory in its parent.
type Watcher struct {
	dir    string
	w      *fsnotify.Watcher
	events chan struct{}
	done   chan struct{}
	once   sync.Once

	mu      sync.Mutex
	watched map[string]bool
}

// Watch starts watching dir (the telepane runtime directory).
func Watch(dir string) (*Watcher, error) {
	w, err := fsnotify.NewWatcher()
	if err != nil {
		return nil, err
	}
	rw := &Watcher{
		dir:     filepath.Clean(dir),
		w:       w,
		events:  make(chan struct{}, 1),
		done:    make(chan struct{}),
		watched: map[string]bool{},
	}
	rw.sync()
	go rw.loop()
	return rw, nil
}

// Events returns a channel that receives a signal whenever remote data may have changed.
func (w *Watcher) Events() <-chan struct{} { return w.events }

// Close stops watching and releases resources.
func (w *Watcher) Close() error {
	var err error
	w.once.Do(func() {
		close(w.done)
		err = w.w.Close()
	})
	return err
}

func (w *Watcher) add(path string) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.watched[path] {
		return false
	}
	if err := w.w.Add(path); err != nil {
		return false
	}
	w.watched[path] = true
	return true
}

// sync adds watches for every directory that exists now and returns whether it added any.
func (w *Watcher) sync() bool {
	// Always watch the parent so the runtime directory can appear (or be recreated) later.
	added := w.add(filepath.Dir(w.dir))
	if info, err := os.Stat(w.dir); err != nil || !info.IsDir() {
		return added
	}
	if w.add(w.dir) {
		added = true
	}
	if w.add(filepath.Join(w.dir, "hosts")) {
		added = true
	}
	mirror := filepath.Join(w.dir, "mirror")
	_ = filepath.WalkDir(mirror, func(path string, d fs.DirEntry, err error) error {
		if err != nil || !d.IsDir() {
			return nil
		}
		if w.add(path) {
			added = true
		}
		return nil
	})
	return added
}

func (w *Watcher) relevant(ev fsnotify.Event) bool {
	if filepath.Dir(ev.Name) == filepath.Dir(w.dir) && filepath.Clean(ev.Name) != w.dir {
		return false // noise in the parent directory while waiting for the runtime directory
	}
	return true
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
	arm := func() {
		if timer == nil {
			timer = time.NewTimer(debounce)
			timerCh = timer.C
		} else {
			timer.Reset(debounce)
		}
	}

	for {
		select {
		case <-w.done:
			if timer != nil {
				timer.Stop()
			}
			return
		case ev, ok := <-w.w.Events:
			if !ok {
				return
			}
			if !w.relevant(ev) {
				continue
			}
			if ev.Has(fsnotify.Remove) || ev.Has(fsnotify.Rename) {
				w.mu.Lock()
				// fsnotify drops the watches of a removed directory and its children.
				for path := range w.watched {
					if path == ev.Name || strings.HasPrefix(path, ev.Name+string(filepath.Separator)) {
						delete(w.watched, path)
					}
				}
				w.mu.Unlock()
			}
			if ev.Has(fsnotify.Create) && w.sync() {
				// New directories may already hold files we missed: make consumers reload.
				arm()
			}
			arm()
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
