//go:build linux

package inboxwire

import (
	"fmt"
	"net"
	"syscall"
)

// PeerUID returns the uid of the process at the other end of a Unix socket
// (SO_PEERCRED). It cannot be forged by an unprivileged peer
// (send.sender-from-os).
func PeerUID(c net.Conn) (uint32, error) {
	uc, ok := c.(*net.UnixConn)
	if !ok {
		return 0, fmt.Errorf("inboxwire: peer credentials need a unix socket, got %T", c)
	}
	raw, err := uc.SyscallConn()
	if err != nil {
		return 0, fmt.Errorf("inboxwire: raw conn: %w", err)
	}
	var cred *syscall.Ucred
	var credErr error
	if err := raw.Control(func(fd uintptr) {
		cred, credErr = syscall.GetsockoptUcred(int(fd), syscall.SOL_SOCKET, syscall.SO_PEERCRED)
	}); err != nil {
		return 0, fmt.Errorf("inboxwire: control: %w", err)
	}
	if credErr != nil {
		return 0, fmt.Errorf("inboxwire: SO_PEERCRED: %w", credErr)
	}
	return cred.Uid, nil
}
