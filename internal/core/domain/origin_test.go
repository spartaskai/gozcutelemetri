package domain

import (
	"strings"
	"testing"
)

func TestNewOriginCleansWhatClientsWrite(t *testing.T) {
	for name, c := range map[string]struct {
		client, method, host, uri string
		want                      Origin
	}{
		"usual":                {"192.0.2.1", "GET", "www.example.com", "/a/b", Origin{"192.0.2.1", "GET", "www.example.com", "/a/b"}},
		"query":                {"", "GET", "", "/reset?token=secret?x", Origin{Method: "GET", Path: "/reset"}},
		"only a query":         {"", "GET", "", "?token=secret", Origin{Method: "GET"}},
		"IPv6":                 {"2001:DB8:0::1", "", "", "", Origin{Client: "2001:db8::1"}},
		"IPv4 in IPv6":         {"::ffff:192.0.2.1", "", "", "", Origin{Client: "192.0.2.1"}},
		"zone":                 {"fe80::1%eth0", "", "", "", Origin{Client: "fe80::1"}},
		"no address":           {"unix:", "", "", "", Origin{}},
		"address with port":    {"192.0.2.1:80", "", "", "", Origin{}},
		"host in capitals":     {"", "", "WWW.Example.COM:8443", "", Origin{Host: "www.example.com:8443"}},
		"other characters":     {"", "", "", "/a b\x00\x1b[31m\u202e\xff", Origin{Path: "/a%20b%00%1B[31m%E2%80%AE%FF"}},
		"long method":          {"", strings.Repeat("X", 50), "", "", Origin{Method: strings.Repeat("X", MaxMethodLength)}},
		"cut before a % group": {"", "", "", strings.Repeat("a", MaxPathLength-2) + "é", Origin{Path: strings.Repeat("a", MaxPathLength-2)}},
	} {
		if got := NewOrigin(c.client, c.method, c.host, c.uri); got != c.want {
			t.Errorf("%s: got %+v, want %+v", name, got, c.want)
		}
	}
}

// A batch that is refused is lost as a whole, so nothing a client can write may lead to that.
func FuzzNewOriginIsAlwaysValid(f *testing.F) {
	f.Add("192.0.2.1", "GET", "www.example.com", "/a?b")
	f.Add("fe80::1%"+strings.Repeat("z", 100), strings.Repeat("é", 100), strings.Repeat("Ⱥ", 200), strings.Repeat("\xff", 400))
	f.Fuzz(func(t *testing.T, client, method, host, uri string) {
		o := NewOrigin(client, method, host, uri)
		if !o.valid() {
			t.Errorf("not valid: %+v", o)
		}
		for _, text := range []string{o.Client, o.Method, o.Host, o.Path} {
			if strings.ContainsFunc(text, func(r rune) bool { return r <= ' ' || r > '~' }) {
				t.Errorf("not printable: %q", text)
			}
		}
		if strings.Contains(o.Path, "?") {
			t.Errorf("query left in %q", o.Path)
		}
	})
}
