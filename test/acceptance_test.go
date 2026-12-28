//go:build acceptance && linux

// Package test holds the acceptance test of the whole program: go test -tags acceptance ./test
package test

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"math/rand/v2"
	"net"
	"net/http"
	"net/http/cookiejar"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"
)

const (
	writeFor    = 35 * time.Second
	writeEvery  = 4 * time.Millisecond
	rotateEvery = 6 * time.Second
	settleFor   = 90 * time.Second // the panel shows a minute when it is over
	password    = "acceptance password"
)

// process is one role of the program. It is killed without warning and started again.
type process struct {
	t       *testing.T
	program string
	args    []string
	log     *os.File
	cmd     *exec.Cmd
	kills   int
}

func (p *process) start() {
	p.cmd = exec.Command(p.program, p.args...)
	p.cmd.Stderr = p.log
	if err := p.cmd.Start(); err != nil {
		p.t.Error(err)
	}
}

func (p *process) kill() {
	if err := p.cmd.Process.Kill(); err != nil {
		p.t.Error(err)
	}
	p.cmd.Wait() // reports the signal
	p.kills++
}

// killing kills the process at random moments until stop is closed, and leaves it running.
func (p *process) killing(stop <-chan struct{}, atMost time.Duration) {
	for {
		select {
		case <-stop:
			return
		case <-time.After(atMost/4 + rand.N(atMost*3/4)):
		}
		p.kill()
		time.Sleep(rand.N(1500 * time.Millisecond))
		p.start()
	}
}

// weblog writes an access log and counts what a reader has to find in it.
type weblog struct {
	t      *testing.T
	path   string
	line   func(at time.Time, status int) string
	rotate func(w *weblog, turn int)

	mu    sync.Mutex
	file  *os.File
	good  int
	bad   int
	class map[int]int
}

func (w *weblog) open() {
	f, err := os.OpenFile(w.path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		w.t.Error(err)
	}
	w.file = f
}

func (w *weblog) write(done <-chan struct{}) {
	statuses := []int{200, 200, 200, 204, 301, 404, 404, 500}
	for i := 0; ; i++ {
		select {
		case <-done:
			return
		case <-time.After(writeEvery):
		}
		status := statuses[rand.N(len(statuses))]
		text := w.line(time.Now(), status)
		w.mu.Lock()
		switch {
		case i%100 == 99:
			text = "\x00 this is not a log line \xff"
			w.bad++
		default:
			w.good++
			w.class[status/100]++
		}
		if i%10 == 0 { // the end of a line can arrive later
			half := len(text) / 2
			w.put(text[:half])
			time.Sleep(time.Millisecond)
			text = text[half:]
		}
		w.put(text + "\n")
		w.mu.Unlock()
	}
}

func (w *weblog) put(text string) {
	if _, err := w.file.WriteString(text); err != nil {
		w.t.Error(err)
	}
}

func (w *weblog) rotating(done <-chan struct{}) {
	for turn := 1; ; turn++ {
		select {
		case <-done:
			return
		case <-time.After(rotateEvery):
			w.rotate(w, turn)
		}
	}
}

// rename is how Caddy and "create" in logrotate work: the old file is written for a moment longer.
func rename(w *weblog, turn int) {
	stamp := time.Now().UTC().Format("2006-01-02T15-04-05.000")
	old := strings.TrimSuffix(w.path, ".log") + "-" + stamp + ".log"
	if err := os.Rename(w.path, old); err != nil {
		w.t.Error(err)
	}
	time.Sleep(300 * time.Millisecond)
	w.mu.Lock()
	previous := w.file
	w.open()
	w.mu.Unlock()
	if err := previous.Close(); err != nil {
		w.t.Error(err)
	}
	if turn%2 == 0 {
		time.Sleep(time.Second)
		compress(w.t, old)
	}
}

// copyTruncate is "copytruncate" in logrotate. Writing is paused, because logrotate itself loses what
// is written between its copy and its cut.
func copyTruncate(w *weblog, turn int) {
	w.mu.Lock()
	defer w.mu.Unlock()
	content, err := os.ReadFile(w.path)
	if err != nil {
		w.t.Error(err)
	}
	if err := os.WriteFile(fmt.Sprintf("%s-%08d", w.path, turn), content, 0o600); err != nil {
		w.t.Error(err)
	}
	if err := os.Truncate(w.path, 0); err != nil {
		w.t.Error(err)
	}
}

func compress(t *testing.T, path string) {
	content, err := os.ReadFile(path)
	if err != nil {
		t.Error(err)
	}
	var b bytes.Buffer
	z := gzip.NewWriter(&b)
	if _, err := z.Write(content); err != nil {
		t.Error(err)
	}
	if err := z.Close(); err != nil {
		t.Error(err)
	}
	if err := os.WriteFile(path+".gz", b.Bytes(), 0o600); err != nil {
		t.Error(err)
	}
	if err := os.Remove(path); err != nil {
		t.Error(err)
	}
}

// client returns a scanner that never asks for the same path twice, or one of 80 usual clients. Together
// they fill more rows than the server keeps, and fewer than the 100 clients that the panel lists.
func client() (address, path string) {
	if rand.N(2) == 0 {
		return "198.51.100.1", fmt.Sprintf("/%d%s?token=secret", rand.Int64(), strings.Repeat("/long", rand.N(100)))
	}
	return fmt.Sprintf("192.0.2.%d", 1+rand.N(80)), fmt.Sprintf("/page/%d?token=secret", rand.N(20))
}

func caddyLine(at time.Time, status int) string {
	address, path := client()
	return fmt.Sprintf(`{"level":"info","ts":%f,"logger":"http.log.access","msg":"handled request","request":{"remote_ip":"%s","method":"GET","host":"www.example.com","uri":"%s"},"duration":0.012,"size":100,"status":%d}`,
		float64(at.UnixMicro())/1e6, address, path, status)
}

func nginxLine(at time.Time, status int) string {
	address, path := client()
	request := "GET " + path + " HTTP/1.1"
	if status == http.StatusNotFound && rand.N(10) == 0 {
		request = `\x16\x03\x01 not HTTP`
	}
	return fmt.Sprintf(`%s - - [%s] "%s" %d 100 "-" "acceptance"`, address, at.Format("02/Jan/2006:15:04:05 -0700"), request, status)
}

func freeAddress(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().String()
}

func command(t *testing.T, input, name string, args ...string) string {
	t.Helper()
	cmd := exec.Command(name, args...)
	cmd.Stdin = strings.NewReader(input)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%s %s: %v\n%s", name, strings.Join(args, " "), err, out)
	}
	return string(out)
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

// Every line written to a log is counted exactly once, although the agent and the server are killed
// again and again and both logs are rotated.
func TestEveryLineIsCountedOnce(t *testing.T) {
	dir := t.TempDir()
	path := func(name string) string { return filepath.Join(dir, name) }
	program := path("gozcutelemetri")
	command(t, "", "go", "build", "-o", program, "../cmd/gozcutelemetri")
	ingest, panel := freeAddress(t), freeAddress(t)
	writeFile(t, path("server.yaml"), fmt.Sprintf("data_dir: %s\ningest: {listen: '%s'}\npanel: {listen: '%s'}\n", path("data"), ingest, panel))
	command(t, password+"\n", program, "set-password", "-config", path("server.yaml"))
	added := command(t, "", program, "add-server", "-config", path("server.yaml"), "-name", "web-1")
	secrets := regexp.MustCompile(`key: +(\S+)\nfingerprint: (\S+)`).FindStringSubmatch(added)
	if secrets == nil {
		t.Fatalf("unexpected answer %q", added)
	}
	writeFile(t, path("key"), secrets[1])
	writeFile(t, path("agent.yaml"), fmt.Sprintf(`server: {url: 'https://%s', key_file: %s, fingerprint: '%s'}
spool: {dir: %s}
logs:
  - {name: caddy, type: caddy, path: %s, from_start: true}
  - {name: nginx, type: nginx, path: %s, from_start: true}
`, ingest, path("key"), secrets[2], path("spool"), path("caddy.log"), path("nginx.log")))

	logs := []*weblog{
		{t: t, path: path("caddy.log"), line: caddyLine, rotate: rename, class: map[int]int{}},
		{t: t, path: path("nginx.log"), line: nginxLine, rotate: copyTruncate, class: map[int]int{}},
	}
	output, err := os.Create(path("output.txt"))
	if err != nil {
		t.Fatal(err)
	}
	server := &process{t: t, program: program, args: []string{"server", "-config", path("server.yaml")}, log: output}
	agent := &process{t: t, program: program, args: []string{"agent", "-config", path("agent.yaml")}, log: output}
	server.start()
	agent.start()
	defer agent.kill()
	defer server.kill()
	t.Cleanup(func() {
		if t.Failed() {
			content, err := os.ReadFile(path("output.txt"))
			t.Logf("%s%v", content, err)
		}
	})

	stop := make(chan struct{})
	var running sync.WaitGroup
	for _, w := range logs {
		w.open()
		running.Go(func() { w.write(stop) })
		running.Go(func() { w.rotating(stop) })
	}
	running.Go(func() { server.killing(stop, 7*time.Second) })
	running.Go(func() { agent.killing(stop, 4*time.Second) })
	time.Sleep(writeFor)
	close(stop)
	running.Wait()

	p := signIn(t, "http://"+panel)
	for _, w := range logs {
		name := strings.TrimSuffix(filepath.Base(w.path), ".log")
		got := p.waitFor(name, w.good)
		for class, want := range w.class {
			if got[class] != want {
				t.Errorf("%s: %d requests with status %dxx, want %d", name, got[class], class, want)
			}
		}
		t.Logf("%s: wrote %d requests and %d broken lines, stored %v", name, w.good, w.bad, got)
		answer := p.errors(name)
		if strings.Contains(answer, "secret") {
			t.Errorf("%s: a query string was stored", name)
		}
		var lists struct {
			Clients struct {
				Items []struct{ Requests int }
			}
			URLs struct{ Total int }
		}
		if err := json.Unmarshal([]byte(answer), &lists); err != nil {
			t.Fatal(err)
		}
		listed := 0
		for _, c := range lists.Clients.Items {
			listed += c.Requests
		}
		if want := w.class[4] + w.class[5]; listed != want {
			t.Errorf("%s: %d errors in the list of clients, want %d", name, listed, want)
		}
		t.Logf("%s: %d errors of %d clients for %d URLs", name, listed, len(lists.Clients.Items), lists.URLs.Total)
	}
	t.Logf("killed the server %d times and the agent %d times", server.kills, agent.kills)
	if server.kills < 3 || agent.kills < 5 {
		t.Error("the test did not kill often enough to prove anything")
	}
}

type panelClient struct {
	t    *testing.T
	base string
	http *http.Client
}

func signIn(t *testing.T, base string) *panelClient {
	t.Helper()
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	p := &panelClient{t: t, base: base, http: &http.Client{Jar: jar, Timeout: 10 * time.Second}}
	for deadline := time.Now().Add(settleFor); ; time.Sleep(200 * time.Millisecond) {
		response, err := p.http.Post(base+"/api/session", "application/json", strings.NewReader(`{"password":"`+password+`"}`))
		if err == nil {
			response.Body.Close()
			if response.StatusCode == http.StatusNoContent {
				return p
			}
			err = fmt.Errorf("sign-in: %s", response.Status)
		}
		if time.Now().After(deadline) {
			t.Fatal(err)
		}
	}
}

// waitFor returns the stored requests per status class once there are enough, or what is there when
// the time is up. It looks a second time after a pause, so that too many are noticed as well.
func (p *panelClient) waitFor(source string, total int) map[int]int {
	p.t.Helper()
	for deadline := time.Now().Add(settleFor); time.Now().Before(deadline); time.Sleep(500 * time.Millisecond) {
		sum := 0
		for _, n := range p.stored(source) {
			sum += n
		}
		if sum >= total {
			break
		}
	}
	time.Sleep(5 * time.Second)
	return p.stored(source)
}

func (p *panelClient) errors(source string) string {
	p.t.Helper()
	response, err := p.http.Get(p.base + "/api/servers/1/errors?range=1h&source=" + source)
	if err != nil {
		p.t.Fatal(err)
	}
	defer response.Body.Close()
	body, err := io.ReadAll(response.Body)
	if err != nil || response.StatusCode != http.StatusOK {
		p.t.Fatalf("errors: %s, %v", response.Status, err)
	}
	return string(body)
}

func (p *panelClient) stored(source string) map[int]int {
	p.t.Helper()
	response, err := p.http.Get(p.base + "/api/servers/1/metrics?range=1h&source=" + source)
	if err != nil {
		p.t.Fatal(err)
	}
	defer response.Body.Close()
	var body struct {
		PointSeconds float64 `json:"point_seconds"`
		Requests     []struct {
			Class  int        `json:"class"`
			Values []*float64 `json:"values"`
		} `json:"requests"`
	}
	if err := json.NewDecoder(response.Body).Decode(&body); err != nil {
		p.t.Fatal(err)
	}
	counts := map[int]int{}
	for _, series := range body.Requests {
		for _, v := range series.Values {
			if v != nil {
				counts[series.Class] += int(math.Round(*v * body.PointSeconds))
			}
		}
	}
	return counts
}
