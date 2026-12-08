package term

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

const (
	readPerPoll = 1 << 20
	skipBehind  = 8 << 20
)

// Chunk is new output read from one task's log.
type Chunk struct {
	ID   string
	Data []byte
}

const streamPerPoll = 256 << 10

type followed struct {
	path   string
	file   *os.File
	done   bool
	noSkip bool
}

// Follower tails the log files of running tasks by offset, reading at most 1 MiB of each per poll.
type Follower struct {
	files  map[string]*followed
	order  []string
	buf    []byte
	noSkip bool
}

// NewFollower returns a follower with nothing to follow.
func NewFollower() *Follower {
	return &Follower{files: map[string]*followed{}, buf: make([]byte, readPerPoll)}
}

// NewStreamFollower returns a follower for result streams: it reads at most 256 KiB of each per poll and never skips ahead,
// because a skipped part would lose test results.
func NewStreamFollower() *Follower {
	return &Follower{files: map[string]*followed{}, buf: make([]byte, streamPerPoll), noSkip: true}
}

// Add starts following the log at path for task id.
func (f *Follower) Add(id, path string) {
	if _, ok := f.files[id]; ok || path == "" {
		return
	}
	f.files[id] = &followed{path: path, noSkip: f.noSkip}
	f.order = append(f.order, id)
}

// Finish marks id ended: its log is read to the end, then closed.
func (f *Follower) Finish(id, path string) {
	f.Add(id, path)
	if t, ok := f.files[id]; ok {
		t.done = true
	}
}

// Close closes every open log.
func (f *Follower) Close() {
	for _, t := range f.files {
		if t.file != nil {
			_ = t.file.Close()
		}
	}
	f.files, f.order = map[string]*followed{}, nil
}

// Poll returns what each followed log gained since the last poll; a log far behind skips ahead and says so.
func (f *Follower) Poll() []Chunk {
	var out []Chunk
	keep := f.order[:0]
	for _, id := range f.order {
		t := f.files[id]
		data, end := t.read(f.buf)
		if len(data) > 0 {
			out = append(out, Chunk{ID: id, Data: data})
		}
		if end && t.done {
			if t.file != nil {
				_ = t.file.Close()
			}
			delete(f.files, id)
			continue
		}
		keep = append(keep, id)
	}
	f.order = keep
	return out
}

func (t *followed) read(buf []byte) ([]byte, bool) {
	if t.file == nil {
		file, err := openIn(t.path)
		if err != nil {
			return nil, true
		}
		t.file = file
	}
	var note []byte
	if info, err := t.file.Stat(); err == nil && !t.noSkip {
		if at, err := t.file.Seek(0, io.SeekCurrent); err == nil && info.Size()-at > skipBehind {
			skip := info.Size() - readPerPoll - at
			if _, err := t.file.Seek(skip, io.SeekCurrent); err == nil {
				note = fmt.Appendf(nil, "\n[shinsoku: %d bytes skipped here to keep up; the full log has them]\n", skip)
			}
		}
	}
	n, err := t.file.Read(buf)
	data := append(note, buf[:n]...)
	return data, n < len(buf) || errors.Is(err, io.EOF)
}

func openIn(path string) (*os.File, error) {
	root, err := os.OpenRoot(filepath.Dir(path))
	if err != nil {
		return nil, err
	}
	defer root.Close()
	return root.Open(filepath.Base(path))
}
