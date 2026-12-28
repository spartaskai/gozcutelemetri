// Package tail follows a log file line by line through rotation and restarts.
package tail

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/spartaskai/gozcutelemetri/internal/core/ports"
)

const (
	bufferSize = 128 << 10
	maxLine    = 100 << 10 // longer lines are skipped; Docker's longest entry fits, 16 KiB escaped sixfold
	maxLines   = 500       // lines handed over at once
	headSize   = 1 << 10   // bytes that identify a file
)

// cursor is the read position inside one file.
type cursor struct {
	offset int64
	head   []byte
	// skipping is set in the middle of a line that is too long.
	skipping bool
}

func (c *cursor) position() ports.Position {
	if len(c.head) == 0 {
		return ports.Position{Offset: c.offset}
	}
	return ports.Position{Offset: c.offset, Head: hash(c.head), HeadLen: len(c.head)}
}

func (c *cursor) pass(b []byte) {
	if room := headSize - len(c.head); room > 0 {
		c.head = append(c.head, b[:min(room, len(b))]...)
	}
	c.offset += int64(len(b))
}

// take reads complete lines from buf, which starts at the cursor, and moves past them. A partial
// last line stays unread. The returned lines point into buf.
func (c *cursor) take(buf []byte) (lines [][]byte, skipped uint64) {
	for len(buf) > 0 && len(lines) < maxLines {
		end := bytes.IndexByte(buf, '\n')
		if end < 0 {
			if len(buf) > maxLine {
				if !c.skipping {
					skipped++
				}
				c.skipping = true
				c.pass(buf)
			}
			return lines, skipped
		}
		line := bytes.TrimRight(buf[:end], "\r")
		c.pass(buf[:end+1])
		buf = buf[end+1:]
		switch {
		case c.skipping:
			c.skipping = false
		case len(line) > maxLine:
			skipped++
		case len(line) > 0:
			lines = append(lines, line)
		}
	}
	return lines, skipped
}

func hash(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// cursorAt returns a cursor at offset in f, with the head read from the file.
func cursorAt(f *os.File, offset int64) (*cursor, error) {
	head := make([]byte, min(offset, headSize))
	if _, err := io.ReadFull(io.NewSectionReader(f, 0, int64(len(head))), head); err != nil {
		return nil, fmt.Errorf("read start of %s: %w", f.Name(), err)
	}
	return &cursor{offset: offset, head: head}, nil
}

// holds reports whether f is the file that position p was taken from.
func holds(f *os.File, p ports.Position) (bool, error) {
	info, err := f.Stat()
	if err != nil {
		return false, fmt.Errorf("stat %s: %w", f.Name(), err)
	}
	if info.Size() < p.Offset {
		return false, nil
	}
	return startsWith(io.NewSectionReader(f, 0, int64(p.HeadLen)), p)
}

func startsWith(r io.Reader, p ports.Position) (bool, error) {
	if p.HeadLen < 0 || p.HeadLen > headSize {
		return false, nil
	}
	head := make([]byte, p.HeadLen)
	_, err := io.ReadFull(r, head)
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("read start of file: %w", err)
	}
	return p.HeadLen == 0 || hash(head) == p.Head, nil
}
