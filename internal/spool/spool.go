// Package spool keeps batches on disk until the server has stored them. Each file holds the records
// and the reader positions after them, so records and positions can never disagree after a crash.
package spool

import (
	"compress/gzip"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/spartaskai/gozcutelemetri/internal/core/domain"
	"github.com/spartaskai/gozcutelemetri/internal/core/ports"
)

const (
	batchSuffix = ".batch"
	tempSuffix  = ".tmp"
	stateName   = "state.json"
	lockName    = "lock"
	fileMode    = 0o600
	dirMode     = 0o700
)

// ErrFull means the batch does not fit in the configured size. Nothing was written.
var ErrFull = errors.New("spool is full")

// Records is the content of a batch before it gets its sequence number.
type Records struct {
	Requests []domain.HTTPRequest
	Metrics  []domain.MetricSample
}

type state struct {
	Stream    string                    `json:"stream"`
	LastSeq   uint64                    `json:"last_seq"`
	Positions map[string]ports.Position `json:"positions"`
}

type batchFile struct {
	Positions map[string]ports.Position `json:"positions"`
	Batch     domain.Batch              `json:"batch"`
}

type queued struct {
	seq  uint64
	size int64
}

// Spool is a first-in, first-out queue of batches in one directory. It is safe for concurrent use.
type Spool struct {
	dir     string
	maxSize int64
	lock    *os.File
	// Added and Freed get a value after a batch was added or removed.
	Added chan struct{}
	Freed chan struct{}

	mu    sync.Mutex
	state state
	queue []queued
	size  int64
	// unsaved is set while the state on disk is older than the newest batch.
	unsaved bool
}

// Open reads the spool in dir, creating it when needed, and locks it against a second agent.
func Open(dir string, maxSize int64) (*Spool, error) {
	if err := os.MkdirAll(dir, dirMode); err != nil {
		return nil, fmt.Errorf("create spool: %w", err)
	}
	lock, err := lockFile(filepath.Join(dir, lockName))
	if err != nil {
		return nil, fmt.Errorf("lock spool %s: %w", dir, err)
	}
	s := &Spool{dir: dir, maxSize: maxSize, lock: lock, Added: make(chan struct{}, 1), Freed: make(chan struct{}, 1)}
	if err := s.load(); err != nil {
		return nil, errors.Join(err, lock.Close())
	}
	return s, nil
}

func (s *Spool) Close() error { return s.lock.Close() }

func (s *Spool) load() error {
	if err := s.loadState(); err != nil {
		return err
	}
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		return fmt.Errorf("list spool: %w", err)
	}
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), tempSuffix) { // left by a crash while writing
			if err := os.Remove(filepath.Join(s.dir, e.Name())); err != nil {
				return fmt.Errorf("remove unfinished file: %w", err)
			}
			continue
		}
		name, ok := strings.CutSuffix(e.Name(), batchSuffix)
		if !ok {
			continue
		}
		seq, err := strconv.ParseUint(name, 10, 64)
		if err != nil {
			return fmt.Errorf("unexpected file %s in spool", e.Name())
		}
		info, err := e.Info()
		if err != nil {
			return fmt.Errorf("stat batch: %w", err)
		}
		s.queue = append(s.queue, queued{seq: seq, size: info.Size()})
		s.size += info.Size()
	}
	slices.SortFunc(s.queue, func(a, b queued) int {
		if a.seq < b.seq {
			return -1
		}
		return 1
	})
	return s.recoverLast()
}

func (s *Spool) loadState() error {
	content, err := os.ReadFile(filepath.Join(s.dir, stateName))
	if errors.Is(err, fs.ErrNotExist) {
		id := make([]byte, 16)
		if _, err := rand.Read(id); err != nil {
			return fmt.Errorf("create stream id: %w", err)
		}
		s.state = state{Stream: hex.EncodeToString(id), Positions: map[string]ports.Position{}}
		return s.writeState(s.state)
	}
	if err != nil {
		return fmt.Errorf("read spool state: %w", err)
	}
	if err := json.Unmarshal(content, &s.state); err != nil {
		return fmt.Errorf("read spool state: %w", err)
	}
	if s.state.Positions == nil {
		s.state.Positions = map[string]ports.Position{}
	}
	return nil
}

// recoverLast takes over the newest batch when the agent stopped between writing it and the state.
func (s *Spool) recoverLast() error {
	if len(s.queue) == 0 || s.queue[len(s.queue)-1].seq <= s.state.LastSeq {
		return nil
	}
	seq := s.queue[len(s.queue)-1].seq
	content, err := s.readBatch(seq)
	if err != nil {
		return err
	}
	next := state{Stream: s.state.Stream, LastSeq: seq, Positions: merge(s.state.Positions, content.Positions)}
	if err := s.writeState(next); err != nil {
		return err
	}
	s.state = next
	return nil
}

// Position returns the saved position of a source, or nil when it was never read.
func (s *Spool) Position(source string) *ports.Position {
	s.mu.Lock()
	defer s.mu.Unlock()
	if p, ok := s.state.Positions[source]; ok {
		return &p
	}
	return nil
}

// Append stores records together with the positions of the sources after them.
func (s *Spool) Append(r Records, positions map[string]ports.Position) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	next := state{Stream: s.state.Stream, LastSeq: s.state.LastSeq + 1, Positions: merge(s.state.Positions, positions)}
	content := batchFile{Positions: positions, Batch: domain.Batch{
		Protocol: domain.ProtocolVersion, Stream: next.Stream, Seq: next.LastSeq,
		Requests: r.Requests, Metrics: r.Metrics,
	}}
	size, err := s.writeBatch(next.LastSeq, content)
	if err != nil {
		return err
	}
	s.queue = append(s.queue, queued{seq: next.LastSeq, size: size})
	s.size += size
	s.state = next
	// The batch holds the positions too, so a failure here loses nothing while the batch exists.
	// Remove tries again and keeps the batch until the state is on disk.
	s.unsaved = s.writeState(next) != nil
	notify(s.Added)
	return nil
}

// SavePositions stores positions that moved over lines without records.
func (s *Spool) SavePositions(positions map[string]ports.Position) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	next := state{Stream: s.state.Stream, LastSeq: s.state.LastSeq, Positions: merge(s.state.Positions, positions)}
	if err := s.writeState(next); err != nil {
		return err
	}
	s.state = next
	return nil
}

// Oldest returns the batch to send next, and false when the spool is empty.
func (s *Spool) Oldest() (domain.Batch, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.queue) == 0 {
		return domain.Batch{}, false, nil
	}
	content, err := s.readBatch(s.queue[0].seq)
	if err != nil {
		return domain.Batch{}, false, err
	}
	return content.Batch, true, nil
}

// OldestSeq returns the number of the batch to send next without reading it.
func (s *Spool) OldestSeq() (uint64, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.queue) == 0 {
		return 0, false
	}
	return s.queue[0].seq, true
}

// Remove deletes the oldest batch after the server stored it.
func (s *Spool) Remove(seq uint64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.queue) == 0 || s.queue[0].seq != seq {
		return fmt.Errorf("batch %d is not the oldest in the spool", seq)
	}
	if s.unsaved {
		if err := s.writeState(s.state); err != nil {
			return err
		}
		s.unsaved = false
	}
	if err := os.Remove(s.batchPath(seq)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("remove batch: %w", err)
	}
	s.size -= s.queue[0].size
	s.queue = s.queue[1:]
	notify(s.Freed)
	return nil
}

func merge(old, changed map[string]ports.Position) map[string]ports.Position {
	merged := maps.Clone(old)
	maps.Copy(merged, changed)
	return merged
}

func notify(c chan struct{}) {
	select {
	case c <- struct{}{}:
	default: // a signal is already waiting
	}
}

func (s *Spool) batchPath(seq uint64) string {
	return filepath.Join(s.dir, fmt.Sprintf("%020d%s", seq, batchSuffix))
}

func (s *Spool) readBatch(seq uint64) (content batchFile, err error) {
	file, err := os.Open(s.batchPath(seq))
	if err != nil {
		return content, fmt.Errorf("open batch: %w", err)
	}
	defer file.Close()
	unzipped, err := gzip.NewReader(file)
	if err != nil {
		return content, fmt.Errorf("read batch %d: %w", seq, err)
	}
	if err := json.NewDecoder(unzipped).Decode(&content); err != nil {
		return content, fmt.Errorf("read batch %d: %w", seq, err)
	}
	return content, nil
}

// writeBatch writes the file under a temporary name, checks that it fits, and renames it.
func (s *Spool) writeBatch(seq uint64, content batchFile) (int64, error) {
	path := s.batchPath(seq)
	size, err := writeSynced(path+tempSuffix, func(f *os.File) error {
		zipped, err := gzip.NewWriterLevel(f, gzip.BestSpeed)
		if err != nil {
			return err
		}
		if err := json.NewEncoder(zipped).Encode(content); err != nil {
			return err
		}
		return zipped.Close()
	})
	if err != nil {
		return 0, errors.Join(fmt.Errorf("write batch: %w", err), removeIfExists(path+tempSuffix))
	}
	if s.size+size > s.maxSize {
		return 0, errors.Join(ErrFull, removeIfExists(path+tempSuffix))
	}
	return size, s.publish(path)
}

func (s *Spool) writeState(st state) error {
	path := filepath.Join(s.dir, stateName)
	_, err := writeSynced(path+tempSuffix, func(f *os.File) error { return json.NewEncoder(f).Encode(st) })
	if err != nil {
		return errors.Join(fmt.Errorf("write spool state: %w", err), removeIfExists(path+tempSuffix))
	}
	return s.publish(path)
}

func (s *Spool) publish(path string) error {
	if err := os.Rename(path+tempSuffix, path); err != nil {
		return fmt.Errorf("publish %s: %w", filepath.Base(path), err)
	}
	return syncDir(s.dir)
}

func writeSynced(path string, write func(*os.File) error) (int64, error) {
	file, err := os.OpenFile(path, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, fileMode)
	if err != nil {
		return 0, err
	}
	err = write(file)
	if err == nil {
		err = file.Sync()
	}
	var size int64
	if info, statErr := file.Stat(); statErr == nil {
		size = info.Size()
	} else {
		err = errors.Join(err, statErr)
	}
	return size, errors.Join(err, file.Close())
}

func removeIfExists(path string) error {
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("remove %s: %w", filepath.Base(path), err)
	}
	return nil
}
