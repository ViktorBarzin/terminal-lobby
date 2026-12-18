//go:build !linux

package inboxwire

import (
	"errors"
	"net"
)

// PeerUID is Linux-only. This stub keeps agent-api buildable and vet-able
// on other systems (constitution: runnable by anyone).
func PeerUID(c net.Conn) (uint32, error) { return 0, errors.ErrUnsupported }
