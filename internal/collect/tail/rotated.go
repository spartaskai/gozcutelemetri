package tail

import (
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/spartaskai/gozcutelemetri/internal/core/ports"
)

const gzipSuffix = ".gz"

// rotatedFile is an older log beside the current one.
type rotatedFile struct {
	path string
	info fs.FileInfo
	// dated is set when the name contains the time of the rotation.
	dated bool
}

// drainRotated finds the older log that position p belongs to and reads the rest of it, then every
// log rotated after it, so that several rotations in a row are caught up. It stops at the current
// log, which may be renamed at any moment.
func (t *Tailer) drainRotated(ctx context.Context, current *os.File, p ports.Position, handle Handler) error {
	if p.Offset == 0 {
		return nil
	}
	files, err := listRotated(t.Path)
	if err != nil {
		return err
	}
	currentInfo, err := current.Stat()
	if err != nil {
		return fmt.Errorf("stat log: %w", err)
	}
	for i, f := range files {
		same, err := rotatedHolds(f, p)
		if err != nil {
			return err
		}
		if !same {
			continue
		}
		if err := drain(ctx, f, p, handle); err != nil {
			return err
		}
		for _, later := range files[i+1:] {
			if os.SameFile(later.info, currentInfo) {
				return nil
			}
			if err := drain(ctx, later, ports.Position{}, handle); err != nil {
				return err
			}
		}
		return nil
	}
	t.Log.Warn("the log is a new one and the old one is no longer there; lines written in between may be missing", "path", t.Path)
	return nil
}

// listRotated returns the older logs of path, oldest first. While a log is being compressed both
// forms exist; the uncompressed one is used because the other is not finished.
func listRotated(path string) ([]rotatedFile, error) {
	dir, base := filepath.Split(path)
	entries, err := os.ReadDir(filepath.Clean(dir))
	if err != nil {
		return nil, fmt.Errorf("list rotated logs: %w", err)
	}
	found := map[string]rotatedFile{}
	for _, e := range entries {
		plain := strings.TrimSuffix(e.Name(), gzipSuffix)
		rotated, dated := isRotatedName(base, plain)
		if !e.Type().IsRegular() || !rotated {
			continue
		}
		if _, exists := found[plain]; exists && plain != e.Name() {
			continue
		}
		info, err := e.Info()
		if errors.Is(err, os.ErrNotExist) {
			continue // compressed or removed since the listing
		}
		if err != nil {
			return nil, fmt.Errorf("stat rotated log: %w", err)
		}
		found[plain] = rotatedFile{path: filepath.Join(dir, e.Name()), info: info, dated: dated}
	}
	files := make([]rotatedFile, 0, len(found))
	for _, f := range found {
		files = append(files, f)
	}
	slices.SortFunc(files, compareAge)
	return files, nil
}

// compareAge orders by the time in the name when there is one: compressing a log changes its
// modification time under Caddy, but not under logrotate.
func compareAge(a, b rotatedFile) int {
	if a.dated && b.dated {
		return strings.Compare(a.path, b.path)
	}
	return a.info.ModTime().Compare(b.info.ModTime())
}

// isRotatedName knows the two naming schemes: "access.log.1" and "access.log-20260102" (logrotate),
// and the dated "access-2026-01-02T15-04-05.000.log" (Caddy).
func isRotatedName(base, name string) (rotated, dated bool) {
	for _, sep := range []string{".", "-"} {
		if rest, ok := strings.CutPrefix(name, base+sep); ok {
			return rest != "" && strings.Trim(rest, "0123456789-_:") == "", false
		}
	}
	ext := filepath.Ext(base)
	rest, ok := strings.CutPrefix(name, strings.TrimSuffix(base, ext)+"-")
	dated = ok && ext != "" && strings.HasSuffix(rest, ext) && rest[0] >= '0' && rest[0] <= '9'
	return dated, dated
}

func openRotated(f rotatedFile) (io.Reader, *os.File, error) {
	file, err := os.Open(f.path)
	if err != nil {
		return nil, nil, fmt.Errorf("open rotated log: %w", err)
	}
	if !strings.HasSuffix(f.path, gzipSuffix) {
		return file, file, nil
	}
	unzipped, err := gzip.NewReader(file)
	if err != nil {
		return nil, nil, errors.Join(fmt.Errorf("read rotated log %s: %w", f.path, err), file.Close())
	}
	return unzipped, file, nil
}

func rotatedHolds(f rotatedFile, p ports.Position) (bool, error) {
	r, file, err := openRotated(f)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer file.Close()
	return startsWith(r, p)
}

// drain reads a finished log from position p to its end.
func drain(ctx context.Context, f rotatedFile, p ports.Position, handle Handler) error {
	r, file, err := openRotated(f)
	if err != nil {
		return err
	}
	defer file.Close()

	cur := &cursor{}
	if _, err := io.CopyN(passWriter{cur}, r, p.Offset); err != nil {
		if errors.Is(err, io.EOF) {
			return nil // shorter than the position: everything in it was read
		}
		return fmt.Errorf("skip read part of %s: %w", f.path, err)
	}
	buf := make([]byte, bufferSize)
	carry := 0
	for {
		n, readErr := io.ReadFull(r, buf[carry:])
		data, err := handOver(ctx, cur, buf[:carry+n], handle)
		if err != nil {
			return err
		}
		carry = copy(buf, data)
		if errors.Is(readErr, io.EOF) || errors.Is(readErr, io.ErrUnexpectedEOF) {
			break
		}
		if readErr != nil {
			return fmt.Errorf("read rotated log %s: %w", f.path, readErr)
		}
	}
	if carry > 0 {
		cur.pass(buf[:carry])
		return handle(ctx, Chunk{Skipped: 1, Next: cur.position()})
	}
	return nil
}

// handOver passes on the complete lines in data and returns what is left.
func handOver(ctx context.Context, cur *cursor, data []byte, handle Handler) ([]byte, error) {
	for {
		before := cur.offset
		lines, skipped := cur.take(data)
		used := cur.offset - before
		if used == 0 {
			return data, nil
		}
		data = data[used:]
		if err := handle(ctx, Chunk{Lines: lines, Skipped: skipped, Next: cur.position()}); err != nil {
			return nil, err
		}
	}
}

// passWriter moves a cursor over the bytes written to it.
type passWriter struct{ cur *cursor }

func (w passWriter) Write(b []byte) (int, error) {
	w.cur.pass(b)
	return len(b), nil
}
