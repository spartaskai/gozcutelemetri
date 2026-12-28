package domain

import (
	"net/netip"
	"strings"
)

// Limits of an Origin in bytes. A full batch of the longest ones still fits into one delivery.
const (
	MaxClientLength = 45 // the longest text form of an IPv6 address
	MaxMethodLength = 16
	MaxHostLength   = 100
	MaxPathLength   = 300
)

// IsError reports whether a request was answered with an error.
func IsError(status int) bool {
	class := ClassOf(status)
	return class == ClassClientError || class == ClassServerError
}

// Origin says who asked for what. A part that the log does not contain is empty.
type Origin struct {
	Client string `json:"ip,omitempty"`
	Method string `json:"me,omitempty"`
	Host   string `json:"ho,omitempty"`
	Path   string `json:"pa,omitempty"`
}

// NewOrigin cleans what a log says about a request. The client of the web server chose most of it, so
// nothing is an error here: an address that is none becomes empty, a long text is cut, and every
// character outside printable ASCII is percent-encoded. The query string is removed, because it can
// contain secrets.
func NewOrigin(client, method, host, uri string) Origin {
	path, _, _ := strings.Cut(uri, "?")
	return Origin{
		Client: address(client),
		Method: printable(method, MaxMethodLength),
		Host:   printable(strings.ToLower(host), MaxHostLength),
		Path:   printable(path, MaxPathLength),
	}
}

// address returns the usual text form of an IP address, so that one client has one spelling.
func address(s string) string {
	ip, err := netip.ParseAddr(s)
	if err != nil {
		return ""
	}
	return ip.Unmap().WithZone("").String()
}

// printable encodes and cuts s to at most limit bytes, without cutting an encoded character in half.
func printable(s string, limit int) string {
	const hex = "0123456789ABCDEF"
	var b strings.Builder
	for i := range len(s) {
		c := s[i]
		size := 1
		plain := c > ' ' && c <= '~'
		if !plain {
			size = 3
		}
		if b.Len()+size > limit {
			break
		}
		if plain {
			b.WriteByte(c)
		} else {
			b.Write([]byte{'%', hex[c>>4], hex[c&15]})
		}
	}
	return b.String()
}

func (o *Origin) valid() bool {
	return len(o.Client) <= MaxClientLength && len(o.Method) <= MaxMethodLength &&
		len(o.Host) <= MaxHostLength && len(o.Path) <= MaxPathLength
}
