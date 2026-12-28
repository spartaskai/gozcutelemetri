package tail

import (
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/spartaskai/gozcutelemetri/internal/core/ports"
)

// The tests run in a synctest bubble: waiting for the quiet period takes no real time.

type reader struct {
	t       *testing.T
	path    string
	start   bool
	lines   []string
	skipped uint64
	last    *ports.Position
	stop    context.CancelFunc
	done    chan error
}

func newReader(t *testing.T, fromStart bool) *reader {
	t.Helper()
	return &reader{t: t, path: filepath.Join(t.TempDir(), "access.log"), start: fromStart}
}

// run starts reading where the last run stopped, like an agent that was restarted.
func (r *reader) run() {
	r.t.Helper()
	ctx, cancel := context.WithCancel(r.t.Context())
	r.stop, r.done = cancel, make(chan error, 1)
	tailer := &Tailer{Path: r.path, FromStart: r.start, Log: slog.New(slog.DiscardHandler)}
	go func() {
		r.done <- tailer.Run(ctx, r.last, func(_ context.Context, c Chunk) error {
			for _, line := range c.Lines {
				r.lines = append(r.lines, string(line))
			}
			r.skipped += c.Skipped
			r.last = &c.Next
			return nil
		})
	}()
	r.settle()
}

func (r *reader) settle() {
	time.Sleep(3 * defaultPoll)
	synctest.Wait()
}

func (r *reader) halt() {
	r.t.Helper()
	r.stop()
	if err := <-r.done; !errors.Is(err, context.Canceled) {
		r.t.Fatalf("reader ended with %v", err)
	}
}

func (r *reader) want(skipped uint64, lines ...string) {
	r.t.Helper()
	if !slices.Equal(r.lines, lines) || r.skipped != skipped {
		r.t.Fatalf("got %d lines %.300q and %d skipped, want %d lines %.300q and %d skipped",
			len(r.lines), r.lines, r.skipped, len(lines), lines, skipped)
	}
}

func (r *reader) write(name, text string) {
	r.t.Helper()
	f, err := os.OpenFile(filepath.Join(filepath.Dir(r.path), name), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		r.t.Fatal(err)
	}
	if _, err := f.WriteString(text); err != nil {
		r.t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		r.t.Fatal(err)
	}
}

func (r *reader) rename(from, to string) {
	r.t.Helper()
	dir := filepath.Dir(r.path)
	if err := os.Rename(filepath.Join(dir, from), filepath.Join(dir, to)); err != nil {
		r.t.Fatal(err)
	}
}

func (r *reader) compress(name string) {
	r.t.Helper()
	path := filepath.Join(filepath.Dir(r.path), name)
	content, err := os.ReadFile(path)
	if err != nil {
		r.t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		r.t.Fatal(err)
	}
	f, err := os.Create(path + ".gz")
	if err != nil {
		r.t.Fatal(err)
	}
	z := gzip.NewWriter(f)
	if _, err := z.Write(content); err != nil {
		r.t.Fatal(err)
	}
	if err := errors.Join(z.Close(), f.Close(), os.Chtimes(path+".gz", info.ModTime(), info.ModTime()), os.Remove(path)); err != nil {
		r.t.Fatal(err)
	}
}

// age gives a rotated file its place in time, because file times do not follow the test's clock.
func (r *reader) age(name string, minutes int) {
	r.t.Helper()
	at := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC).Add(-time.Duration(minutes) * time.Minute)
	if err := os.Chtimes(filepath.Join(filepath.Dir(r.path), name), at, at); err != nil {
		r.t.Fatal(err)
	}
}

func needsRename(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("Windows does not rename a log that is being read")
	}
}

func bubble(t *testing.T, fromStart bool, test func(t *testing.T, r *reader)) {
	t.Helper()
	synctest.Test(t, func(t *testing.T) { test(t, newReader(t, fromStart)) })
}

func TestAPartialLineWaitsForItsEnd(t *testing.T) {
	bubble(t, true, func(_ *testing.T, r *reader) {
		r.write("access.log", "one\ntw")
		r.run()
		r.want(0, "one")
		r.write("access.log", "o\r\n\nthree\n")
		r.settle()
		r.want(0, "one", "two", "three")
		r.halt()
	})
}

func TestARestartNeitherLosesNorRepeatsLines(t *testing.T) {
	bubble(t, true, func(_ *testing.T, r *reader) {
		r.write("access.log", "one\ntwo\nth")
		r.run()
		r.halt()
		r.write("access.log", "ree\nfour\n")
		r.run()
		r.want(0, "one", "two", "three", "four")
		r.halt()
	})
}

func TestTheFirstStartBeginsAtTheEndOfAnExistingLog(t *testing.T) {
	bubble(t, false, func(_ *testing.T, r *reader) {
		r.write("access.log", "old\nhalf of an old li")
		r.run()
		r.write("access.log", "ne\nnew\n")
		r.settle()
		r.want(0, "new")
		r.halt()
	})
}

func TestTheFirstStartIsNotRepeatedAfterARestart(t *testing.T) {
	bubble(t, false, func(_ *testing.T, r *reader) {
		r.write("access.log", "old\n")
		r.run()
		r.halt()
		r.write("access.log", "while the agent was down\n")
		r.run()
		r.want(0, "while the agent was down")
		r.halt()
	})
}

func TestLongLinesAreSkippedOnce(t *testing.T) {
	bubble(t, true, func(_ *testing.T, r *reader) {
		r.write("access.log", "one\n"+strings.Repeat("x", 5*bufferSize)+"\ntwo\n"+strings.Repeat("y", maxLine+1)+"\nthree\n")
		r.run()
		r.want(2, "one", "two", "three")
		r.halt()
	})
}

func TestALongLineThatArrivesInPiecesIsSkippedOnce(t *testing.T) {
	bubble(t, true, func(_ *testing.T, r *reader) {
		r.run2(t, "one\n"+strings.Repeat("x", maxLine+10), strings.Repeat("x", maxLine+10), "end\ntwo\n")
		r.want(1, "one", "two")
		r.halt()
	})
}

// run2 starts with the first piece and adds the others while the log is being read.
func (r *reader) run2(t *testing.T, first string, others ...string) {
	t.Helper()
	r.write("access.log", first)
	r.run()
	for _, text := range others {
		r.write("access.log", text)
		r.settle()
	}
}

func TestManyLinesComeInOrder(t *testing.T) {
	bubble(t, true, func(_ *testing.T, r *reader) {
		var want []string
		for i := range 20_000 {
			want = append(want, fmt.Sprintf("line %d with some more text to fill the buffer", i))
		}
		r.write("access.log", strings.Join(want, "\n")+"\n")
		r.run()
		r.want(0, want...)
		r.halt()
	})
}

func TestARenamedLogIsReadToItsEnd(t *testing.T) {
	needsRename(t)
	bubble(t, true, func(_ *testing.T, r *reader) {
		r.run2(t, "one\n")
		r.rename("access.log", "access.log.1")
		r.write("access.log", "three\n")
		time.Sleep(quietPeriod / 2)
		r.write("access.log.1", "two\nnever finis") // the web server has not reopened its log yet
		time.Sleep(2 * quietPeriod)
		r.settle()
		r.want(1, "one", "two", "three")
		r.write("access.log", "four\n")
		r.settle()
		r.want(1, "one", "two", "three", "four")
		r.halt()
	})
}

func TestTwoRotationsInARowLoseNothing(t *testing.T) {
	needsRename(t)
	bubble(t, true, func(_ *testing.T, r *reader) {
		r.run2(t, "one\n")
		r.rename("access.log", "access.log.2")
		r.age("access.log.2", 2)
		r.write("access.log.1", "two\n")
		r.age("access.log.1", 1)
		r.write("access.log", "three\n")
		time.Sleep(2 * quietPeriod)
		r.settle()
		r.want(0, "one", "two", "three")
		r.halt()
	})
}

func TestACopiedAndTruncatedLogIsReadToItsEnd(t *testing.T) {
	bubble(t, true, func(t *testing.T, r *reader) {
		r.run2(t, "one\ntwo\n")
		// Between two looks: one more line, the copy, the cut, and a longer new log.
		r.write("access.log.1", "one\ntwo\nthree\n")
		if err := os.Truncate(r.path, 0); err != nil {
			t.Fatal(err)
		}
		r.write("access.log", "four is longer than everything before it\n")
		r.settle()
		r.want(0, "one", "two", "three", "four is longer than everything before it")
		r.halt()
	})
}

func TestSeveralRotationsWhileTheAgentWasDown(t *testing.T) {
	for _, names := range [][]string{
		{"access.log.3", "access.log.2", "access.log.1"},
		{"access-2026-03-01T10-00-00.000.log", "access-2026-03-01T11-00-00.000.log", "access-2026-03-01T12-00-00.000.log"},
	} {
		t.Run(names[0], func(t *testing.T) {
			bubble(t, true, func(_ *testing.T, r *reader) {
				r.write("unrelated.log.1", "other\n")
				r.write("access.log.backup", "other\n")
				r.write("access.log", "one\n")
				r.run()
				r.halt()
				r.write("access.log", "two\n")
				r.rename("access.log", names[0])
				r.write(names[1], "three\n")
				r.write(names[2], "four\n")
				r.write("access.log", "five\n")
				r.age(names[0], 30)
				r.age(names[1], 20)
				r.age(names[2], 10)
				r.compress(names[0])
				r.compress(names[1])
				r.run()
				r.want(0, "one", "two", "three", "four", "five")
				r.halt()
			})
		})
	}
}

func TestCaddyLogsAreOrderedByNameNotByCompressionTime(t *testing.T) {
	bubble(t, true, func(_ *testing.T, r *reader) {
		older, newer := "access-2026-03-01T10-00-00.000.log", "access-2026-03-01T11-00-00.000.log"
		r.write("access.log", "one\n")
		r.run()
		r.halt()
		r.rename("access.log", older)
		r.write(newer, "two\n")
		r.write("access.log", "three\n")
		r.compress(older)
		r.age(newer, 60)
		r.age(older+".gz", 0)
		r.run()
		r.want(0, "one", "two", "three")
		r.halt()
	})
}

func TestALogThatIsGoneIsAnError(t *testing.T) {
	needsRename(t)
	bubble(t, true, func(t *testing.T, r *reader) {
		r.run2(t, "one\n")
		r.rename("access.log", "elsewhere")
		time.Sleep(2 * missingPeriod)
		if err := <-r.done; err == nil || !strings.Contains(err.Error(), "is gone") {
			t.Fatalf("got %v", err)
		}
		r.stop()
	})
}

// A container that is created again has its log in another place. The old one is removed at once.
func TestALogThatMovesIsReadFromItsStart(t *testing.T) {
	needsRename(t)
	bubble(t, false, func(t *testing.T, r *reader) {
		dir, name := filepath.Dir(r.path), "first.log"
		tailer := &Tailer{Locate: func() (string, error) { return filepath.Join(dir, name), nil }, Log: slog.New(slog.DiscardHandler)}
		run := func(ctx context.Context) error {
			return tailer.Run(ctx, r.last, func(_ context.Context, c Chunk) error {
				for _, line := range c.Lines {
					r.lines = append(r.lines, string(line))
				}
				r.last = &c.Next
				return nil
			})
		}
		r.write(name, "old\n")
		done := make(chan error, 1)
		go func() { done <- run(t.Context()) }()
		r.settle()
		r.write(name, "one\n")
		r.write(name, "two\n")
		if err := os.Remove(filepath.Join(dir, name)); err != nil {
			t.Fatal(err)
		}
		r.write("second.log", "three\n")
		name = "second.log"
		if err := <-done; err == nil || !strings.Contains(err.Error(), "is gone") {
			t.Fatalf("got %v", err)
		}
		r.write(name, "four\n")
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		if err := run(ctx); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("got %v", err)
		}
		r.want(0, "one", "two", "three", "four")
	})
}

func TestALogThatAppearsLaterIsReadFromItsStart(t *testing.T) {
	bubble(t, false, func(t *testing.T, r *reader) {
		tailer := &Tailer{Path: r.path, Log: slog.New(slog.DiscardHandler)}
		handle := func(_ context.Context, c Chunk) error {
			for _, line := range c.Lines {
				r.lines = append(r.lines, string(line))
			}
			return nil
		}
		if err := tailer.Run(t.Context(), nil, handle); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("got %v", err)
		}
		r.write("access.log", "first\n")
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		if err := tailer.Run(ctx, nil, handle); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("got %v", err)
		}
		r.want(0, "first")
	})
}
