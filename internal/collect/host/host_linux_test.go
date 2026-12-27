package host

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/spartaskai/gozcutelemetri/internal/core/domain"
)

var noon = time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)

func writeProc(t *testing.T, dir, cpu, eth0 string) {
	t.Helper()
	for name, content := range map[string]string{
		"stat":    "cpu  " + cpu + "\ncpu0 " + cpu + "\nbtime 1\n",
		"loadavg": "1.50 1.00 0.50 1/200 1234\n",
		"meminfo": "MemTotal: 1000 kB\nMemFree: 100 kB\nMemAvailable: 400 kB\n",
		"net/route": "Iface\tDestination\tGateway\tFlags\tRefCnt\tUse\tMetric\tMask\tMTU\tWindow\tIRTT\n" +
			"eth0\t00000000\t010011AC\t0003\t0\t0\t0\t00000000\t0\t0\t0\n" +
			"docker0\t000011AC\t00000000\t0001\t0\t0\t0\t0000FFFF\t0\t0\t0\n",
		"net/dev": "Inter-|   Receive                                                |  Transmit\n" +
			" face |bytes    packets errs drop fifo frame compressed multicast|bytes    packets errs drop fifo colls carrier compressed\n" +
			"docker0: 9 0 0 0 0 0 0 0 9 0 0 0 0 0 0 0\n" +
			"  eth0: " + eth0 + " 0 0 0 0 0 0 0 " + eth0 + "0 0 0 0 0 0 0 0\n",
	} {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// procfs reads the network files through the entry of the current process.
	if err := os.Symlink(".", filepath.Join(dir, "self")); err != nil && !os.IsExist(err) {
		t.Fatal(err)
	}
}

func TestMeasure(t *testing.T) {
	dir := t.TempDir()
	// user nice system idle iowait irq softirq steal guest guest_nice, in hundredths of a second
	writeProc(t, dir, "1000 0 1000 8000 0 0 0 0 500 0", "1000")
	r, err := New(dir, []Disk{{"/", "/"}})
	if err != nil {
		t.Fatal(err)
	}
	measure := func(at time.Time) map[string]float64 {
		samples, err := r.Measure(at)
		if err != nil {
			t.Fatal(err)
		}
		got := map[string]float64{}
		for _, s := range samples {
			got[string(s.Name)+s.Label] = s.Value
		}
		return got
	}
	if got := measure(noon); len(got) != 5 {
		t.Errorf("first round: got %v", got)
	}
	writeProc(t, dir, "1200 0 1100 8600 100 0 0 0 600 0", "6000")
	got := measure(noon.Add(10 * time.Second))
	for name, want := range map[string]float64{
		string(domain.HostCPUUsage): 30, string(domain.HostLoad1): 1.5,
		string(domain.HostMemoryUsed): 600 << 10, string(domain.HostMemoryTotal): 1000 << 10,
		string(domain.HostNetworkReceive) + "eth0": 500, string(domain.HostNetworkTransmit) + "eth0": 5000,
	} {
		if diff := got[name] - want; diff > 0.001 || diff < -0.001 {
			t.Errorf("%s: got %v, want %v", name, got[name], want)
		}
	}
	if used, total := got[string(domain.HostDiskUsed)+"/"], got[string(domain.HostDiskTotal)+"/"]; used <= 0 || total <= used {
		t.Errorf("disk: %v of %v used", used, total)
	}
	if len(got) != 8 {
		t.Errorf("got %v", got)
	}
}

func TestAMissingDiskDoesNotHideTheOthers(t *testing.T) {
	dir := t.TempDir()
	writeProc(t, dir, "1 0 1 1 0 0 0 0 0 0", "1")
	r, err := New(dir, []Disk{{"/", "/"}, {"/data", "/no/such/mount"}})
	if err != nil {
		t.Fatal(err)
	}
	samples, err := r.Measure(noon)
	if err == nil || len(samples) != 5 {
		t.Errorf("got %d samples, %v", len(samples), err)
	}
}
