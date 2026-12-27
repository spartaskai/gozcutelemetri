//go:build !linux

package host

import (
	"errors"
	"time"

	"github.com/spartaskai/gozcutelemetri/internal/core/domain"
)

// Reader exists on other systems only so that the program can be built there.
type Reader struct{}

// New always fails: the measurements come from the Linux kernel.
func New(string, []Disk) (*Reader, error) {
	return nil, errors.New("host metrics need Linux")
}

func (*Reader) Measure(time.Time) ([]domain.MetricSample, error) { return nil, nil }
