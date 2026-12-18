//go:build linux

package inboxwire

import (
	"net"
	"os"
	"path/filepath"
	"testing"
)

func TestPeerUID(t *testing.T) {
	t.Run("send.sender-from-os: the peer uid of a unix socket caller is its OS uid", func(t *testing.T) {
		ln, err := net.Listen("unix", filepath.Join(t.TempDir(), "s"))
		if err != nil {
			t.Fatal(err)
		}
		defer ln.Close()
		got := make(chan uint32, 1)
		errs := make(chan error, 1)
		go func() {
			c, err := ln.Accept()
			if err != nil {
				errs <- err
				return
			}
			defer c.Close()
			uid, err := PeerUID(c)
			if err != nil {
				errs <- err
				return
			}
			got <- uid
		}()
		c, err := net.Dial("unix", ln.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		select {
		case uid := <-got:
			if uid != uint32(os.Getuid()) {
				t.Fatalf("PeerUID = %d, want %d", uid, os.Getuid())
			}
		case err := <-errs:
			t.Fatal(err)
		}
	})
	t.Run("send.sender-from-os: a non-unix connection is an error", func(t *testing.T) {
		a, b := net.Pipe()
		defer a.Close()
		defer b.Close()
		if _, err := PeerUID(a); err == nil {
			t.Fatal("err = nil")
		}
	})
}
