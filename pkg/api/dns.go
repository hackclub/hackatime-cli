package api

import (
	"bufio"
	"context"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
)

// androidFallbackNameservers are used when Termux has no resolv.conf either.
// nolint:gochecknoglobals
var androidFallbackNameservers = []string{"8.8.8.8:53", "1.1.1.1:53"}

// androidNameservers returns the DNS servers for Go's resolver on Android.
// Android has no /etc/resolv.conf, so without one Go queries [::1]:53 and
// 127.0.0.1:53, where nothing listens. Termux keeps its own resolv.conf
// under $PREFIX/etc.
func androidNameservers(prefix string) []string {
	if prefix == "" {
		prefix = "/data/data/com.termux/files/usr"
	}

	f, err := os.Open(filepath.Join(prefix, "etc", "resolv.conf")) // nolint:gosec
	if err != nil {
		return androidFallbackNameservers
	}

	defer f.Close() // nolint:errcheck,gosec

	var servers []string

	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) < 2 || fields[0] != "nameserver" || net.ParseIP(fields[1]) == nil {
			continue
		}

		servers = append(servers, net.JoinHostPort(fields[1], "53"))
	}

	if len(servers) == 0 {
		return androidFallbackNameservers
	}

	return servers
}

// newNameserverResolver returns a pure Go resolver that sends every query to
// servers in turn, whatever address Go's own configuration picked.
func newNameserverResolver(servers []string) *net.Resolver {
	var next atomic.Uint32

	return &net.Resolver{
		PreferGo: true,
		Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
			server := servers[int(next.Add(1)-1)%len(servers)]

			var d net.Dialer

			return d.DialContext(ctx, network, server)
		},
	}
}
