package host

import (
	"errors"
	"fmt"

	"slices"
	"syscall"
	"time"

	"github.com/prometheus/procfs"

	"github.com/spartaskai/gozcutelemetri/internal/collect/sample"
	"github.com/spartaskai/gozcutelemetri/internal/core/domain"
)

// Reader measures CPU, memory, disks and network.
type Reader struct {
	proc  procfs.FS
	disks []Disk

	cpu     procfs.CPUStat
	hasCPU  bool
	network sample.Rate
}

// New reads from the proc file system at procPath, which differs from /proc when the agent runs in a
// container.
func New(procPath string, disks []Disk) (*Reader, error) {
	proc, err := procfs.NewFS(procPath)
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", procPath, err)
	}
	return &Reader{proc: proc, disks: disks}, nil
}

// Measure implements sample.Measure.
func (r *Reader) Measure(now time.Time) ([]domain.MetricSample, error) {
	var samples []domain.MetricSample
	var failures []error
	for _, part := range []func(time.Time) ([]domain.MetricSample, error){r.cpuUsage, r.load, r.memory, r.diskUsage, r.networkUsage} {
		values, err := part(now)
		samples = append(samples, values...)
		failures = append(failures, err)
	}
	return samples, errors.Join(failures...)
}

func (r *Reader) cpuUsage(now time.Time) ([]domain.MetricSample, error) {
	stat, err := r.proc.Stat()
	if err != nil {
		return nil, fmt.Errorf("read cpu time: %w", err)
	}
	before, had := r.cpu, r.hasCPU
	r.cpu, r.hasCPU = stat.CPUTotal, true
	if !had {
		return nil, nil
	}
	idle := waiting(r.cpu) - waiting(before)
	total := busy(r.cpu) - busy(before) + idle
	if total <= 0 {
		return nil, nil
	}
	usage := min(max(100*(1-idle/total), 0), 100)
	return []domain.MetricSample{{Time: now, Name: domain.HostCPUUsage, Value: usage}}, nil
}

func waiting(c procfs.CPUStat) float64 { return c.Idle + c.Iowait }

// busy leaves out guest time, which is already part of user time.
func busy(c procfs.CPUStat) float64 {
	return c.User + c.Nice + c.System + c.IRQ + c.SoftIRQ + c.Steal
}

func (r *Reader) load(now time.Time) ([]domain.MetricSample, error) {
	load, err := r.proc.LoadAvg()
	if err != nil {
		return nil, fmt.Errorf("read load: %w", err)
	}
	return []domain.MetricSample{{Time: now, Name: domain.HostLoad1, Value: load.Load1}}, nil
}

func (r *Reader) memory(now time.Time) ([]domain.MetricSample, error) {
	info, err := r.proc.Meminfo()
	if err != nil {
		return nil, fmt.Errorf("read memory: %w", err)
	}
	if info.MemTotalBytes == nil || info.MemAvailableBytes == nil {
		return nil, errors.New("read memory: total or available is missing")
	}
	total, available := *info.MemTotalBytes, *info.MemAvailableBytes
	return []domain.MetricSample{
		{Time: now, Name: domain.HostMemoryUsed, Value: float64(total - min(available, total))},
		{Time: now, Name: domain.HostMemoryTotal, Value: float64(total)},
	}, nil
}

// diskUsage counts like df: space reserved for root is neither used nor available.
func (r *Reader) diskUsage(now time.Time) ([]domain.MetricSample, error) {
	var samples []domain.MetricSample
	var failures []error
	for _, disk := range r.disks {
		var s syscall.Statfs_t
		if err := syscall.Statfs(disk.Path, &s); err != nil {
			failures = append(failures, fmt.Errorf("read disk %s: %w", disk.Name, err))
			continue
		}
		used := float64(s.Blocks-s.Bfree) * float64(s.Bsize)
		available := float64(s.Bavail) * float64(s.Bsize)
		samples = append(samples,
			domain.MetricSample{Time: now, Name: domain.HostDiskUsed, Label: disk.Name, Value: used},
			domain.MetricSample{Time: now, Name: domain.HostDiskTotal, Label: disk.Name, Value: used + available})
	}
	return samples, errors.Join(failures...)
}

// networkUsage reads the interfaces that carry the default route. The others on a container host are
// virtual, and would count the same traffic again.
func (r *Reader) networkUsage(now time.Time) ([]domain.MetricSample, error) {
	interfaces, err := r.outwardInterfaces()
	if err != nil {
		return nil, err
	}
	counters, err := r.proc.NetDev()
	if err != nil {
		return nil, fmt.Errorf("read network: %w", err)
	}
	r.network.Begin()
	var samples []domain.MetricSample
	for _, name := range interfaces {
		line, ok := counters[name]
		if !ok {
			continue
		}
		if rate, ok := r.network.Per("receive "+name, float64(line.RxBytes), now); ok {
			samples = append(samples, domain.MetricSample{Time: now, Name: domain.HostNetworkReceive, Label: name, Value: rate})
		}
		if rate, ok := r.network.Per("transmit "+name, float64(line.TxBytes), now); ok {
			samples = append(samples, domain.MetricSample{Time: now, Name: domain.HostNetworkTransmit, Label: name, Value: rate})
		}
	}
	return samples, nil
}

func (r *Reader) outwardInterfaces() ([]string, error) {
	routes, err := r.proc.NetRoute()
	if err != nil {
		return nil, fmt.Errorf("read routes: %w", err)
	}
	var names []string
	for _, route := range routes {
		if route.Destination == 0 && route.Mask == 0 && !slices.Contains(names, route.Iface) {
			names = append(names, route.Iface)
		}
	}
	return names, nil
}
