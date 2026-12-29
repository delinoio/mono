// SPDX-License-Identifier: FSL-1.1-ALv2

package netstack

import (
	"bufio"
	"net/netip"
	"os"
	"strings"
	"sync/atomic"
	"time"
)

// resolvConfNameservers follows the host's resolver file and keeps the last
// valid list during a temporary read failure or rewrite. A snapshot is
// immutable after publication.
type resolvConfNameservers struct {
	path string
	last atomic.Pointer[resolvConfSnapshot]
}

type resolvConfSnapshot struct {
	file    os.FileInfo
	servers []string
}

func (r *resolvConfNameservers) nameservers() []string {
	last := r.last.Load()
	// Within one second of a change, reread even if the size and mtime match.
	// Two quick rewrites can look identical on a file system with coarse mtime.
	if last != nil && time.Since(last.file.ModTime()) > time.Second {
		if fi, err := os.Stat(r.path); err == nil && os.SameFile(last.file, fi) &&
			last.file.Size() == fi.Size() && last.file.ModTime().Equal(fi.ModTime()) {
			return last.servers
		}
	}
	// Keep file I/O outside a lock. A concurrent refresh that has already
	// replaced last takes precedence over this read.
	if next := readResolvConf(r.path); next != nil && r.last.CompareAndSwap(last, next) {
		return next.servers
	}
	if current := r.last.Load(); current != nil {
		return current.servers
	}
	return nil
}

func readResolvConf(path string) *resolvConfSnapshot {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return nil
	}
	var servers []string
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		fields := strings.Fields(sc.Text())
		if len(fields) >= 2 && fields[0] == "nameserver" {
			if addr, err := netip.ParseAddr(fields[1]); err == nil {
				servers = append(servers, netip.AddrPortFrom(addr, 53).String())
			}
		}
	}
	if sc.Err() != nil || len(servers) == 0 {
		return nil
	}
	return &resolvConfSnapshot{file: fi, servers: servers}
}
