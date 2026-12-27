package spool

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/spartaskai/gozcutelemetri/internal/core/domain"
	"github.com/spartaskai/gozcutelemetri/internal/core/ports"
)

const roomy = 1 << 20

func open(t *testing.T, dir string, size int64) *Spool {
	t.Helper()
	s, err := Open(dir, size)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func records(status int) Records {
	return Records{Requests: []domain.HTTPRequest{{Time: time.Unix(1, 0).UTC(), Source: "web", Status: status}}}
}

func at(offset int64) map[string]ports.Position {
	return map[string]ports.Position{"web": {Offset: offset}}
}

func appendTo(t *testing.T, s *Spool, status int, offset int64) {
	t.Helper()
	if err := s.Append(records(status), at(offset)); err != nil {
		t.Fatal(err)
	}
}

func take(t *testing.T, s *Spool) domain.Batch {
	t.Helper()
	b, ok, err := s.Oldest()
	if err != nil || !ok {
		t.Fatalf("no batch: %t, %v", ok, err)
	}
	if err := s.Remove(b.Seq); err != nil {
		t.Fatal(err)
	}
	return b
}

func TestBatchesSurviveARestartInOrder(t *testing.T) {
	dir := t.TempDir()
	s := open(t, dir, roomy)
	appendTo(t, s, 200, 10)
	appendTo(t, s, 201, 20)
	stream := take(t, s).Stream
	s.Close()

	s = open(t, dir, roomy)
	if p := s.Position("web"); p == nil || p.Offset != 20 {
		t.Errorf("position: got %+v, want 20", p)
	}
	b := take(t, s)
	if b.Seq != 2 || b.Stream != stream || b.Requests[0].Status != 201 {
		t.Errorf("got %+v", b)
	}
	appendTo(t, s, 202, 30)
	if b := take(t, s); b.Seq != 3 {
		t.Errorf("sequence number %d was used again or skipped", b.Seq)
	}
	if _, ok, err := s.Oldest(); ok || err != nil {
		t.Errorf("spool is not empty: %t, %v", ok, err)
	}
}

// A crash can happen after the batch was published and before the state was.
func TestTheStateIsRecoveredFromTheNewestBatch(t *testing.T) {
	dir := t.TempDir()
	s := open(t, dir, roomy)
	appendTo(t, s, 200, 10)
	old, err := os.ReadFile(filepath.Join(dir, stateName))
	if err != nil {
		t.Fatal(err)
	}
	appendTo(t, s, 201, 20)
	s.Close()
	if err := os.WriteFile(filepath.Join(dir, stateName), old, fileMode); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "00000000000000000003.batch.tmp"), []byte("half"), fileMode); err != nil {
		t.Fatal(err)
	}

	s = open(t, dir, roomy)
	if p := s.Position("web"); p == nil || p.Offset != 20 {
		t.Errorf("position: got %+v, want 20", p)
	}
	take(t, s)
	take(t, s)
	appendTo(t, s, 202, 30)
	if b := take(t, s); b.Seq != 3 {
		t.Errorf("got sequence number %d, want 3", b.Seq)
	}
}

func TestAStateThatWasNotSavedKeepsItsBatch(t *testing.T) {
	dir := t.TempDir()
	s := open(t, dir, roomy)
	blocker := filepath.Join(dir, stateName+tempSuffix) // a directory in its place makes writing fail
	if err := os.MkdirAll(filepath.Join(blocker, "full"), dirMode); err != nil {
		t.Fatal(err)
	}
	appendTo(t, s, 200, 10)
	b, _, err := s.Oldest()
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Remove(b.Seq); err == nil {
		t.Fatal("the only copy of the positions was deleted")
	}
	if err := os.RemoveAll(blocker); err != nil {
		t.Fatal(err)
	}
	if err := s.Remove(b.Seq); err != nil {
		t.Fatal(err)
	}
	s.Close()
	if p := open(t, dir, roomy).Position("web"); p == nil || p.Offset != 10 {
		t.Errorf("position: got %+v, want 10", p)
	}
}

func TestAFullSpoolChangesNothing(t *testing.T) {
	dir := t.TempDir()
	s := open(t, dir, 300)
	appendTo(t, s, 200, 10)
	for offset := int64(20); ; offset += 10 {
		err := s.Append(records(200), at(offset))
		if errors.Is(err, ErrFull) {
			if p := s.Position("web"); p.Offset != offset-10 {
				t.Errorf("position moved to %d although the batch was refused", p.Offset)
			}
			break
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	take(t, s)
	select {
	case <-s.Freed:
	default:
		t.Error("no signal after room was made")
	}
	appendTo(t, s, 200, 100)
}

func TestASecondAgentCannotUseTheSameSpool(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the lock needs a Unix system")
	}
	dir := t.TempDir()
	open(t, dir, roomy)
	if second, err := Open(dir, roomy); err == nil {
		second.Close()
		t.Error("the spool was opened twice")
	}
}
