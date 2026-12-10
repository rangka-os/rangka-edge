package serial

import (
	"net/url"
	"strings"
	"testing"
)

func TestFromQuery(t *testing.T) {
	for _, tc := range []struct{ q, want string }{
		{"", "9600 8N1"},
		{"baud=2400&data=7&parity=even&stop=1", "2400 7E1"},
		{"baud=4800&parity=O&stop=2", "4800 8O2"},
		{"mode=9600-7E1", "9600 7E1"},
		{"mode=19200,8,N,1", "19200 8N1"},
	} {
		q, _ := url.ParseQuery(tc.q)
		c, err := FromQuery(q)
		if err != nil || c.String() != tc.want {
			t.Errorf("%q: %v %v, want %s", tc.q, c, err, tc.want)
		}
	}
	for _, bad := range []string{"baud=1234", "data=6", "parity=mark", "stop=3", "baud=x", "mode=9600"} {
		q, _ := url.ParseQuery(bad)
		if _, err := FromQuery(q); err == nil || !strings.Contains(err.Error(), "serial") {
			t.Errorf("%q: want an error, got %v", bad, err)
		}
	}
}
