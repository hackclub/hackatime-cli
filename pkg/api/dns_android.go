//go:build android && (!cgo || netgo)

package api

import (
	"net"
	"os"
)

// Builds without cgo use Go's resolver, which needs /etc/resolv.conf.
// nolint:gochecknoinits
func init() {
	if _, err := os.Stat("/etc/resolv.conf"); err == nil {
		return
	}

	net.DefaultResolver = newNameserverResolver(androidNameservers(os.Getenv("PREFIX")))
}
