// SPDX-License-Identifier: Apache-2.0

package connect

import (
	"bufio"
	"encoding/binary"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"os"
	"runtime"
	"strconv"
	"strings"
	"sync"
)

func localFormPeerCheck() func(*http.Request) bool {
	if runtime.GOOS != "linux" {
		return func(*http.Request) bool { return true }
	}
	return requireFormPeer(uint32(os.Getuid()), lookupTCPOwner, os.Stderr)
}

func requireFormPeer(uid uint32, lookup func(client, server netip.AddrPort) (uint32, bool), notice io.Writer) func(*http.Request) bool {
	var warn sync.Once
	return func(r *http.Request) bool {
		// Both addresses come from net/http's accepted connection.
		server, _ := r.Context().Value(http.LocalAddrContextKey).(*net.TCPAddr)
		client, err := netip.ParseAddrPort(r.RemoteAddr)
		if err == nil && server != nil {
			if owner, found := lookup(client, server.AddrPort()); found {
				return owner == uid || owner == 0
			}
		}
		warn.Do(func() {
			slog.New(slog.NewTextHandler(notice, nil)).Warn("Could not verify the local key page connection owner. Supply the key at the terminal prompt, on standard input (--stdin), or in DELINO_GATEWAY_PROVIDER_KEY.")
		})
		return false
	}
}

func lookupTCPOwner(client, server netip.AddrPort) (uint32, bool) {
	clientIP, serverIP := client.Addr().Unmap(), server.Addr().Unmap()
	if !clientIP.IsValid() || !serverIP.IsValid() || clientIP.Is4() != serverIP.Is4() {
		return 0, false
	}
	if clientIP.Is4() {
		if uid, found := readTCPOwner(
			"/proc/net/tcp",
			procTCPEndpoint(clientIP, client.Port()),
			procTCPEndpoint(serverIP, server.Port()),
		); found {
			return uid, true
		}
		// An IPv6 client socket can connect to our IPv4 listener. Linux lists
		// that client in tcp6 with both endpoints encoded as mapped addresses.
		clientIP = netip.AddrFrom16(clientIP.As16())
		serverIP = netip.AddrFrom16(serverIP.As16())
	}
	return readTCPOwner(
		"/proc/net/tcp6",
		procTCPEndpoint(clientIP, client.Port()),
		procTCPEndpoint(serverIP, server.Port()),
	)
}

func readTCPOwner(path, client, server string) (uint32, bool) {
	table, err := os.Open(path)
	if err != nil {
		return 0, false
	}
	defer table.Close()
	// The client-side row lists the request peer as local and our listener as remote.
	return scanTCPOwner(table, client, server)
}

func procTCPEndpoint(ip netip.Addr, port uint16) string {
	// Linux prints each 32-bit address word in native byte order.
	if ip.Is4() {
		word := ip.As4()
		return fmt.Sprintf("%08X:%04X", binary.NativeEndian.Uint32(word[:]), port)
	}
	words := ip.As16()
	return fmt.Sprintf("%08X%08X%08X%08X:%04X", binary.NativeEndian.Uint32(words[0:4]), binary.NativeEndian.Uint32(words[4:8]), binary.NativeEndian.Uint32(words[8:12]), binary.NativeEndian.Uint32(words[12:16]), port)
}

func scanTCPOwner(table io.Reader, client, server string) (uint32, bool) {
	rows := bufio.NewScanner(table)
	for rows.Scan() {
		fields := strings.Fields(rows.Text())
		// Only ESTABLISHED rows with a live inode identify the client owner.
		// Linux can report UID 0 for closing or orphaned sockets.
		if len(fields) < 10 || fields[1] != client || fields[2] != server || fields[3] != "01" {
			continue
		}
		inode, inodeErr := strconv.ParseUint(fields[9], 10, 64)
		uid, uidErr := strconv.ParseUint(fields[7], 10, 32)
		return uint32(uid), uidErr == nil && inodeErr == nil && inode != 0
	}
	return 0, false
}
