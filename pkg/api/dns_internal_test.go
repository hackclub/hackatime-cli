package api

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/net/dns/dnsmessage"
)

func TestAndroidNameservers(t *testing.T) {
	prefix := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(prefix, "etc"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(prefix, "etc", "resolv.conf"), []byte(
		"# Termux\nnameserver 9.9.9.9\nsearch lan\nnameserver not-an-ip\nnameserver 2620:fe::fe\n",
	), 0o600))

	assert.Equal(t, []string{"9.9.9.9:53", "[2620:fe::fe]:53"}, androidNameservers(prefix))
	assert.Equal(t, androidFallbackNameservers, androidNameservers(t.TempDir()))
}

func TestNameserverResolver(t *testing.T) {
	conn, err := net.ListenPacket("udp", "127.0.0.1:0")
	require.NoError(t, err)

	defer conn.Close()

	go func() {
		buf := make([]byte, 512)

		for {
			n, addr, err := conn.ReadFrom(buf)
			if err != nil {
				return
			}

			var msg dnsmessage.Message
			if err := msg.Unpack(buf[:n]); err != nil {
				continue
			}

			msg.Response = true
			msg.RCode = dnsmessage.RCodeSuccess

			q := msg.Questions[0]
			if q.Type == dnsmessage.TypeA {
				msg.Answers = []dnsmessage.Resource{{
					Header: dnsmessage.ResourceHeader{Name: q.Name, Type: q.Type, Class: q.Class, TTL: 60},
					Body:   &dnsmessage.AResource{A: [4]byte{192, 0, 2, 7}},
				}}
			}

			resp, err := msg.Pack()
			if err != nil {
				continue
			}

			_, _ = conn.WriteTo(resp, addr)
		}
	}()

	resolver := newNameserverResolver([]string{conn.LocalAddr().String()})

	addrs, err := resolver.LookupHost(context.Background(), "hackatime.example.")
	require.NoError(t, err)

	assert.Equal(t, []string{"192.0.2.7"}, addrs)
}
