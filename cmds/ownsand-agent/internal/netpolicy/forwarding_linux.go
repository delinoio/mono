// SPDX-License-Identifier: FSL-1.1-ALv2

package netpolicy

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/delinoio/mono/internal/atomicfile"
)

const (
	ipv4SysctlRoot     = "/proc/sys/net/ipv4"
	ipv4Forwarding     = "ip_forward"
	allAcceptRedirects = "conf/all/accept_redirects"
	defaultForwarding  = "conf/default/forwarding"
	forwardingMarker   = "/run/ownsand-agent.ip-forward"
)

// forwardingSnapshot stores the IPv4 settings changed as a side effect of
// ip_forward. Missing fields distinguish a corrupt marker from recorded zeros.
type forwardingSnapshot struct {
	AcceptRedirects      *int     `json:"accept_redirects"`
	DefaultForwarding    *int     `json:"default_forwarding"`
	ForwardingInterfaces []string `json:"forwarding_interfaces"`
}

func (s *forwardingSnapshot) valid() bool {
	if s.AcceptRedirects == nil || s.DefaultForwarding == nil {
		return false
	}
	for _, name := range s.ForwardingInterfaces {
		if name == "" || name == "." || name == ".." || name == "all" || name == "default" || strings.ContainsAny(name, "/\x00") {
			return false
		}
	}
	return true
}

// forwardingOps isolates the marker and Linux host operations for tests.
// A manager calls these operations under its mutex.
type forwardingOps struct {
	marker      string
	readSysctl  func(string) (int, error)
	writeSysctl func(string, int) error
	interfaces  func() ([]string, error)
	bridges     func() ([]string, error)
}

func hostForwardingOps() forwardingOps {
	return forwardingOps{
		marker: forwardingMarker,
		readSysctl: func(name string) (int, error) {
			value, err := os.ReadFile(filepath.Join(ipv4SysctlRoot, name))
			if err != nil {
				return 0, err
			}
			number, err := strconv.ParseInt(strings.TrimSpace(string(value)), 10, 32)
			if err != nil {
				return 0, fmt.Errorf("parse IPv4 sysctl %s: %w", name, err)
			}
			return int(number), nil
		},
		writeSysctl: func(name string, value int) error {
			f, err := os.OpenFile(filepath.Join(ipv4SysctlRoot, name), os.O_WRONLY, 0)
			if err != nil {
				return err
			}
			_, err = f.WriteString(strconv.Itoa(value) + "\n")
			return errors.Join(err, f.Close())
		},
		interfaces: ipv4Interfaces,
		bridges:    func() ([]string, error) { return linuxBridges("/sys/class/net") },
	}
}

func ipv4Interfaces() ([]string, error) {
	entries, err := os.ReadDir(filepath.Join(ipv4SysctlRoot, "conf"))
	if err != nil {
		return nil, err
	}
	var names []string
	for _, entry := range entries {
		if entry.Name() != "all" && entry.Name() != "default" {
			names = append(names, entry.Name())
		}
	}
	return names, nil
}

func linuxBridges(netDevices string) ([]string, error) {
	entries, err := os.ReadDir(netDevices)
	if err != nil {
		return nil, err
	}
	var names []string
	for _, entry := range entries {
		// The class directory can contain attributes such as bonding_masters
		// alongside the symlinks to network devices.
		if entry.Type().IsRegular() {
			continue
		}
		_, err := os.Stat(filepath.Join(netDevices, entry.Name(), "bridge"))
		switch {
		case err == nil:
			names = append(names, entry.Name())
		case !errors.Is(err, os.ErrNotExist):
			return nil, err
		}
	}
	return names, nil
}

// load returns nil for an absent marker and an invalid snapshot for a corrupt
// marker. The latter still proves that forwarding must be turned off.
func (o forwardingOps) load() (*forwardingSnapshot, error) {
	data, err := os.ReadFile(o.marker)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("netpolicy: read IPv4 forwarding marker: %w", err)
	}
	var snapshot forwardingSnapshot
	if err := json.Unmarshal(data, &snapshot); err != nil || !snapshot.valid() {
		return &forwardingSnapshot{}, nil
	}
	return &snapshot, nil
}

// acquire records ownership before any write to ip_forward. The caller must
// apply the guarded table before enabling forwarding.
func (o forwardingOps) acquire() (bool, error) {
	snapshot, err := o.load()
	if err != nil {
		return false, err
	}
	if snapshot != nil {
		if !snapshot.valid() {
			return true, errors.New("netpolicy: invalid IPv4 forwarding marker")
		}
		return true, nil
	}
	forwarding, err := o.readSysctl(ipv4Forwarding)
	switch {
	case err != nil:
		return false, fmt.Errorf("netpolicy: read IPv4 forwarding: %w", err)
	case forwarding == 1:
		return false, nil
	case forwarding != 0:
		return false, fmt.Errorf("netpolicy: unexpected IPv4 forwarding value %d", forwarding)
	}
	prior, err := o.capture()
	if err != nil {
		return false, fmt.Errorf("netpolicy: capture IPv4 forwarding settings: %w", err)
	}
	data, err := json.Marshal(prior)
	if err != nil {
		return false, err
	}
	if err := atomicfile.WriteFile(o.marker, data, atomicfile.Options{Perm: 0o600, Sync: true}); err != nil {
		return false, fmt.Errorf("netpolicy: write IPv4 forwarding marker: %w", err)
	}
	return true, nil
}

func interfaceForwarding(name string) string {
	return filepath.Join("conf", name, "forwarding")
}

func (o forwardingOps) capture() (forwardingSnapshot, error) {
	redirects, err := o.readSysctl(allAcceptRedirects)
	if err != nil {
		return forwardingSnapshot{}, err
	}
	forwarding, err := o.readSysctl(defaultForwarding)
	if err != nil {
		return forwardingSnapshot{}, err
	}
	names, err := o.interfaces()
	if err != nil {
		return forwardingSnapshot{}, err
	}
	snapshot := forwardingSnapshot{AcceptRedirects: &redirects, DefaultForwarding: &forwarding}
	for _, name := range names {
		value, err := o.readSysctl(interfaceForwarding(name))
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return forwardingSnapshot{}, err
		}
		if value == 1 {
			if !utf8.ValidString(name) {
				return forwardingSnapshot{}, fmt.Errorf("cannot record non-UTF-8 interface name %q", name)
			}
			snapshot.ForwardingInterfaces = append(snapshot.ForwardingInterfaces, name)
		}
	}
	return snapshot, nil
}

// restore leaves the marker and guard in place until the caller has restored
// every setting. Linux resets the other values when ip_forward changes, so
// restore it first. A retry after a partial restore is safe.
func (o forwardingOps) restore(logger *slog.Logger, snapshot *forwardingSnapshot) error {
	if err := o.writeSysctl(ipv4Forwarding, 0); err != nil {
		return fmt.Errorf("netpolicy: disable owned IPv4 forwarding: %w", err)
	}
	if !snapshot.valid() {
		logger.Warn("invalid IPv4 forwarding marker; restored global forwarding only")
		return nil
	}
	if err := o.writeSysctl(allAcceptRedirects, *snapshot.AcceptRedirects); err != nil {
		return fmt.Errorf("netpolicy: restore IPv4 redirect setting: %w", err)
	}
	if err := o.writeSysctl(defaultForwarding, *snapshot.DefaultForwarding); err != nil {
		return fmt.Errorf("netpolicy: restore default IPv4 forwarding: %w", err)
	}
	for _, name := range snapshot.ForwardingInterfaces {
		if err := o.writeSysctl(interfaceForwarding(name), 1); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("netpolicy: restore IPv4 forwarding for interface %q: %w", name, err)
		}
	}
	return nil
}

func (o forwardingOps) clear() error {
	if err := os.Remove(o.marker); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("netpolicy: remove IPv4 forwarding marker: %w", err)
	}
	return nil
}

func (o forwardingOps) guard(snapshot *forwardingSnapshot) (string, error) {
	bridges, err := o.bridges()
	if err != nil {
		return "", fmt.Errorf("netpolicy: list bridges for IPv4 forwarding: %w", err)
	}
	var rules strings.Builder
	for _, name := range snapshot.ForwardingInterfaces {
		ifname, err := nftForwardingIfname(name)
		if err != nil {
			return "", err
		}
		fmt.Fprintf(&rules, "\t\tmeta nfproto ipv4 iifname %s accept\n", ifname)
	}
	for _, name := range bridges {
		ifname, err := nftForwardingIfname(name)
		if err != nil {
			return "", err
		}
		fmt.Fprintf(&rules, "\t\tmeta nfproto ipv4 iifname %s oifname %s accept\n", ifname, ifname)
	}
	fmt.Fprintf(&rules, "\t\tmeta nfproto ipv4 iifname != %q oifname != %q drop\n", TapPrefix+"*", TapPrefix+"*")
	return rules.String(), nil
}

func nftForwardingIfname(name string) (string, error) {
	// nft treats a terminal * as a prefix match unless escaped. Reject names
	// that cannot be safely inserted as a single double-quoted literal.
	if strings.ContainsAny(name, "\"\\\n\r") {
		return "", fmt.Errorf("netpolicy: cannot quote IPv4 forwarding interface %q", name)
	}
	if prefix, ok := strings.CutSuffix(name, "*"); ok {
		name = prefix + `\*`
	}
	return "\"" + name + "\"", nil
}
