package tail

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"time"

	"github.com/spartaskai/gozcutelemetri/internal/core/ports"
)

const (
	defaultPoll = 500 * time.Millisecond
	// quietPeriod is how long a renamed log must stay silent before the new file is opened. A web
	// server keeps writing to the old file until it is told to reopen its logs.
	quietPeriod = 3 * time.Second
	// missingPeriod is how long the log may be absent during a rotation.
	missingPeriod = 10 * time.Second
)

// Chunk is a group of lines and the position after them. The lines are valid only during the call.
type Chunk struct {
	Lines   [][]byte
	Skipped uint64
	Next    ports.Position
}

type Handler func(ctx context.Context, c Chunk) error

// Tailer follows one log file. It is not safe for concurrent use.
type Tailer struct {
	Path string
	// Locate finds Path at the start of every Run. It is nil for a log that stays in one place.
	Locate func() (string, error)
	// FromStart reads an existing log from its beginning when there is no saved position.
	FromStart bool
	Poll      time.Duration
	Log       *slog.Logger

	wasMissing bool
}

// Run hands over every line after from until ctx ends. Lines are neither lost nor repeated when the
// next Run starts from the last position handed over.
func (t *Tailer) Run(ctx context.Context, from *ports.Position, handle Handler) error {
	file, err := t.open()
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			t.wasMissing = true // everything in a log that appears later is new
		}
		return fmt.Errorf("open log: %w", err)
	}
	defer func() { closeQuietly(file, t.Log) }()

	cur, err := t.start(ctx, file, from, handle)
	if err != nil {
		return err
	}
	return t.follow(ctx, &file, cur, handle)
}

func (t *Tailer) open() (*os.File, error) {
	if t.Locate != nil {
		path, err := t.Locate()
		if err != nil {
			return nil, err
		}
		t.Path = path
	}
	return os.Open(t.Path)
}

func (t *Tailer) start(ctx context.Context, file *os.File, from *ports.Position, handle Handler) (*cursor, error) {
	if from == nil {
		return t.firstStart(ctx, file, handle)
	}
	same, err := holds(file, *from)
	if err != nil {
		return nil, err
	}
	if same {
		return cursorAt(file, from.Offset)
	}
	if err := t.drainRotated(ctx, file, *from, handle); err != nil {
		return nil, err
	}
	return &cursor{}, nil
}

// firstStart chooses where to begin without a saved position, and hands that position over so that a
// restart does not choose again.
func (t *Tailer) firstStart(ctx context.Context, file *os.File, handle Handler) (*cursor, error) {
	cur := &cursor{}
	if !t.FromStart && !t.wasMissing {
		info, err := file.Stat()
		if err != nil {
			return nil, fmt.Errorf("stat log: %w", err)
		}
		if cur, err = cursorAt(file, info.Size()); err != nil {
			return nil, err
		}
		if cur.offset > 0 {
			last := make([]byte, 1)
			if _, err := file.ReadAt(last, cur.offset-1); err != nil {
				return nil, fmt.Errorf("read end of log: %w", err)
			}
			cur.skipping = last[0] != '\n'
		}
	}
	return cur, handle(ctx, Chunk{Next: cur.position()})
}

// follow reads *file as it grows and replaces it when the log is rotated.
func (t *Tailer) follow(ctx context.Context, file **os.File, cur *cursor, handle Handler) error {
	poll := t.Poll
	if poll <= 0 {
		poll = defaultPoll
	}
	ticker := time.NewTicker(poll)
	defer ticker.Stop()
	buf := make([]byte, bufferSize)
	var quietSince, missingSince time.Time

	for {
		same, err := holds(*file, cur.position())
		if err != nil {
			return err
		}
		if !same { // copied and truncated: the rest of the old content is in the copy
			if err := t.drainRotated(ctx, *file, cur.position(), handle); err != nil {
				return err
			}
			cur = &cursor{}
		}
		progressed, err := readAvailable(ctx, *file, cur, buf, handle)
		if err != nil {
			return err
		}

		state, err := t.pathState(*file)
		if err != nil {
			return err
		}
		if state != pathMissing {
			missingSince = time.Time{}
		} else if missingSince = since(missingSince); time.Since(missingSince) > missingPeriod {
			return fmt.Errorf("log %s is gone", t.Path)
		}
		if state != pathReplaced || progressed {
			quietSince = time.Time{}
		} else if quietSince = since(quietSince); time.Since(quietSince) >= quietPeriod {
			if cur, err = t.switchFile(ctx, file, cur, handle); err != nil {
				return err
			}
			quietSince = time.Time{}
			continue
		}

		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}

func since(t time.Time) time.Time {
	if t.IsZero() {
		return time.Now()
	}
	return t
}

// readAvailable hands over all complete lines and reports whether there were any.
func readAvailable(ctx context.Context, file *os.File, cur *cursor, buf []byte, handle Handler) (progressed bool, err error) {
	for {
		n, err := file.ReadAt(buf, cur.offset)
		if err != nil && !errors.Is(err, io.EOF) {
			return progressed, fmt.Errorf("read log: %w", err)
		}
		before := cur.offset
		lines, skipped := cur.take(buf[:n])
		if cur.offset == before {
			return progressed, nil
		}
		progressed = true
		if err := handle(ctx, Chunk{Lines: lines, Skipped: skipped, Next: cur.position()}); err != nil {
			return progressed, err
		}
	}
}

type pathState int

const (
	pathSame pathState = iota
	pathReplaced
	pathMissing
)

// pathState says whether the log's path still leads to the open file.
func (t *Tailer) pathState(file *os.File) (pathState, error) {
	atPath, err := os.Stat(t.Path)
	if errors.Is(err, fs.ErrNotExist) {
		return pathMissing, nil
	}
	if err != nil {
		return 0, fmt.Errorf("stat log: %w", err)
	}
	opened, err := file.Stat()
	if err != nil {
		return 0, fmt.Errorf("stat open log: %w", err)
	}
	if os.SameFile(atPath, opened) {
		return pathSame, nil
	}
	return pathReplaced, nil
}

// switchFile moves from the renamed log to the new one. What is left of the old log, and logs that
// came and went during the quiet period, are read first.
func (t *Tailer) switchFile(ctx context.Context, file **os.File, cur *cursor, handle Handler) (*cursor, error) {
	next, err := os.Open(t.Path)
	if err != nil {
		return nil, fmt.Errorf("open new log: %w", err)
	}
	closeQuietly(*file, t.Log)
	*file = next
	if err := t.drainRotated(ctx, next, cur.position(), handle); err != nil {
		return nil, err
	}
	return &cursor{}, nil
}

func closeQuietly(f *os.File, log *slog.Logger) {
	if err := f.Close(); err != nil {
		log.Warn("close log", "path", f.Name(), "error", err)
	}
}
