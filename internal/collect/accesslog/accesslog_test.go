package accesslog

import (
	"testing"

	"github.com/spartaskai/gozcutelemetri/internal/core/domain"
)

func TestOnlyErrorsSayWhoAskedForWhat(t *testing.T) {
	whole := domain.Origin{Client: "192.0.2.1", Method: "GET", Path: "/a"}
	for _, c := range []struct {
		status int
		hide   bool
		want   domain.Origin
	}{
		{200, false, domain.Origin{}}, {301, false, domain.Origin{}}, {0, false, domain.Origin{}},
		{404, false, whole}, {500, false, whole},
		{404, true, domain.Origin{Method: "GET", Path: "/a"}}, {200, true, domain.Origin{}},
	} {
		collector := &Collector{HideClients: c.hide}
		if got := collector.origin(&domain.HTTPRequest{Status: c.status, Origin: whole}); got != c.want {
			t.Errorf("status %d, hidden %t: got %+v, want %+v", c.status, c.hide, got, c.want)
		}
	}
}
