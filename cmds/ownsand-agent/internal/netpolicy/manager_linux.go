// SPDX-License-Identifier: FSL-1.1-ALv2

package netpolicy

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"
)

type attachment struct {
	link Link
	tap  string
	dns  dnsForwarder
}

// dnsForwarder is the part of a DNS forwarder that the manager needs after the
// start; tests replace the forwarder.
type dnsForwarder interface {
	setUpstream(string)
	Close()
}

type nftTableState uint8

const (
	nftTableUnknown nftTableState = iota
	nftTablePresent
	nftTableAbsent
)

type refreshMode uint8

const (
	refreshDirect refreshMode = iota
	refreshPeriodic
)

const (
	refreshTimeout   = 10 * time.Second
	linkSetupTimeout = 10 * time.Second
	tapDeleteTimeout = 10 * time.Second
	commandWaitDelay = time.Second
)

// Manager attaches OUTBOUND sandboxes to tap devices and keeps the
// nftables table of the agent current. It needs CAP_NET_ADMIN and the `ip`
// (iproute2) and `nft` commands.
type Manager struct {
	logger *slog.Logger
	mu     sync.Mutex
	// refreshGate serializes refreshes from the route read to the apply, so
	// that a refresh that read older routes cannot apply after a refresh
	// that read newer ones. The channel lets a canceled waiter leave.
	// Take the gate before mu. CleanupHost only advances cleanups, which a
	// refresh in flight checks before it applies.
	refreshGate chan struct{}
	attached    map[string]*attachment
	attaching   int
	used        map[int]bool
	// held maps a paused sandbox without a VM to its link index. The saved
	// guest memory holds the addresses of that link, so no other sandbox may
	// get the index before the sandbox attaches again or ends.
	held map[string]int
	// gateways holds the DNS exception of each tap (the key) that the
	// ruleset renders: Attach stages it before the first policy refresh of
	// the sandbox and removes it when the attachment fails or ends.
	gateways map[string]TapGateway
	rules    string
	// cleanups counts the host clean-ups of CleanupHost. Refresh reads the
	// host routes outside the mutex and applies its ruleset only when no
	// clean-up ran meanwhile, so that a refresh in flight cannot apply the
	// table again after the device removal deleted it.
	cleanups uint64
	// An interrupted host clean-up retries table deletion after restoring
	// the sysctls, while a normal last detach keeps the table without a guard.
	cleanupPending bool
	// interval and refresh are RefreshInterval and refreshPolicy; tests replace
	// them.
	interval time.Duration
	refresh  func(context.Context, refreshMode) error
	// resolvConf is the host resolver file. Tests use a temporary file.
	resolvConf string
	// Tests can observe an attempt just before it takes refreshGate.
	beforeRefreshLock func()
	// Tests replace these host operations so that the manager runs without
	// root.
	run        func(ctx context.Context, name string, args ...string) error
	listTaps   func() ([]string, error)
	startDNS   func(listen netip.AddrPort, upstream string, logger *slog.Logger) (dnsForwarder, error)
	forwarding forwardingOps
	tapExists  func(tap string) bool
	hostRoutes func(context.Context) ([]Route, []netip.Prefix, error)
	// hostInterfaces lists the interface addresses of the host without the
	// agent's own tap devices; Attach checks them against GuestSubnet.
	hostInterfaces func() ([]interfacePrefix, error)
	tableState     func(context.Context) (nftTableState, error)
	applyRules     func(ctx context.Context, rules string) error
}

// NewManager returns a manager.
func NewManager(logger *slog.Logger) *Manager {
	m := &Manager{
		logger:         logger,
		refreshGate:    make(chan struct{}, 1),
		attached:       map[string]*attachment{},
		used:           map[int]bool{},
		held:           map[string]int{},
		gateways:       map[string]TapGateway{},
		interval:       RefreshInterval,
		resolvConf:     "/etc/resolv.conf",
		run:            run,
		listTaps:       listTapDevices,
		startDNS:       startDNSForwarder,
		forwarding:     hostForwardingOps(),
		tapExists:      tapDeviceExists,
		hostRoutes:     hostRoutes,
		hostInterfaces: hostInterfacePrefixes,
		tableState:     probeNftTable,
		applyRules:     applyNftRules,
	}
	m.refresh = m.refreshPolicy
	return m
}

// startDNSForwarder is StartDNS behind the dnsForwarder interface. It returns a
// nil interface, not a nil pointer, when the start fails.
func startDNSForwarder(listen netip.AddrPort, upstream string, logger *slog.Logger) (dnsForwarder, error) {
	f, err := StartDNS(listen, upstream, logger)
	if err != nil {
		return nil, err
	}
	return f, nil
}

// interfacePrefix is one address prefix of a named host interface.
type interfacePrefix struct {
	Name   string
	Prefix netip.Prefix
}

// hostInterfacePrefixes lists the addresses of every host interface except
// the tap devices of the agent.
func hostInterfacePrefixes() ([]interfacePrefix, error) {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil, fmt.Errorf("netpolicy: list interfaces: %w", err)
	}
	var out []interfacePrefix
	for _, iface := range ifaces {
		if strings.HasPrefix(iface.Name, TapPrefix) {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			return nil, fmt.Errorf("netpolicy: read addresses for interface %q: %w", iface.Name, err)
		}
		for _, a := range addrs {
			if ipn, ok := a.(*net.IPNet); ok {
				if p, err := netip.ParsePrefix(ipn.String()); err == nil {
					out = append(out, interfacePrefix{Name: iface.Name, Prefix: p})
				}
			}
		}
	}
	return out, nil
}

// errReservedSubnetConflict is returned by Attach when a host interface that
// is not a sandbox tap device has an address inside GuestSubnet.
var errReservedSubnetConflict = errors.New("netpolicy: host interface address overlaps the reserved sandbox subnet")

// checkReservedSubnet fails when an interface of the host (not a tap device
// of the agent) has an address inside GuestSubnet. The input chain drops
// every packet to GuestSubnet that does not come from a tap device or the
// loopback interface, so such an address would become unreachable.
func checkReservedSubnet(ifaces []interfacePrefix) error {
	for _, ip := range ifaces {
		a := ip.Prefix.Addr().Unmap()
		if a.Is4() && GuestSubnet.Contains(a) {
			return fmt.Errorf("%w: interface %q has address %s inside %s, which OUTBOUND sandboxes reserve; renumber the interface or leave OUTBOUND disabled on this host", errReservedSubnetConflict, ip.Name, ip.Prefix, GuestSubnet)
		}
	}
	return nil
}

// errNoSuchInterface is the text of the error that net.InterfaceByName
// returns for a missing device; the standard library does not export the
// error value.
const errNoSuchInterface = "no such network interface"

// tapDeviceExists reports whether the tap device may still exist. It is
// false only when net.InterfaceByName confirms that the device is absent; an
// unknown lookup failure counts as "may exist", so that the caller keeps the
// reservation.
func tapDeviceExists(tap string) bool {
	return tapDeviceExistsWith(net.InterfaceByName, tap)
}

// tapDeviceExistsWith is tapDeviceExists with an injectable interface lookup,
// so that the absent, present and unknown-failure outcomes are testable
// without depending on the interfaces of the host.
func tapDeviceExistsWith(lookup func(string) (*net.Interface, error), tap string) bool {
	_, err := lookup(tap)
	return err == nil || !strings.Contains(err.Error(), errNoSuchInterface)
}

func hostCommand(ctx context.Context, name string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, name, args...)
	// Bound pipe draining even if another process still holds a pipe open.
	cmd.WaitDelay = commandWaitDelay
	return cmd
}

// applyNftRules replaces the agent's nftables table with `nft -f`.
func applyNftRules(ctx context.Context, rules string) error {
	cmd := hostCommand(ctx, "nft", "-f", "-")
	cmd.Stdin = strings.NewReader(rules)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("netpolicy: apply nftables rules: %w: %s", err, strings.TrimSpace(stderr.String()))
	}
	return nil
}

func probeNftTable(ctx context.Context) (nftTableState, error) {
	err := runCommand(hostCommand(ctx, "nft", "list", "table", "inet", TableName))
	switch {
	case err == nil:
		return nftTablePresent, nil
	case isNftTableAbsent(err):
		return nftTableAbsent, nil
	default:
		return nftTableUnknown, err
	}
}

func run(ctx context.Context, name string, args ...string) error {
	err := runCommand(hostCommand(ctx, name, args...))
	if err != nil && ctx.Err() != nil {
		return errors.Join(ctx.Err(), err)
	}
	return err
}

// commandError is a failed host command. It separates the failure kinds,
// so that a caller classifies only what the command itself reported:
// exited is true when the command ran and ended with a non-zero status (or a
// signal), and stderr is then the diagnostic of that command. A command that
// never ran (lookup failure, or a start failure such as a missing
// interpreter of a script) has exited false and no diagnostic. The wrapped
// error is the *exec.Error, *fs.PathError or *exec.ExitError of os/exec.
type commandError struct {
	command string
	err     error
	exited  bool
	stderr  string
}

func (e *commandError) Error() string {
	return fmt.Sprintf("netpolicy: %s: %v: %s", e.command, e.err, e.stderr)
}

func (e *commandError) Unwrap() error { return e.err }

func runCommand(cmd *exec.Cmd) error {
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		var exitErr *exec.ExitError
		return &commandError{
			command: strings.TrimSpace(cmd.Args[0] + " " + strings.Join(cmd.Args[1:], " ")),
			err:     err,
			exited:  errors.As(err, &exitErr),
			stderr:  strings.TrimSpace(stderr.String()),
		}
	}
	return nil
}

// ipRouteDump runs `ip -4 -o route show table all` and returns its output.
// Tests replace it so that the route source runs without the `ip` command.
var ipRouteDump = func(ctx context.Context) ([]byte, error) {
	return ipDump(ctx, "route", "show", "table", "all")
}

func ipRuleDump(ctx context.Context) ([]byte, error) {
	return ipDump(ctx, "rule", "show")
}

func ipDump(ctx context.Context, args ...string) ([]byte, error) {
	cmd := hostCommand(ctx, "ip", append([]string{"-4", "-o"}, args...)...)
	var stdout bytes.Buffer
	cmd.Stdout = &stdout
	if err := runCommand(cmd); err != nil {
		return nil, err
	}
	return stdout.Bytes(), nil
}

// HostRoutes reads the IPv4 and IPv6 routes and the host prefixes. The host
// prefixes include interface prefixes, excluding the agent's tap devices,
// and destinations selected by IPv4 routing rules that use a table's default
// route. A failed dump is an error: the caller keeps the rules it applied
// last and reports the failure.
func HostRoutes() ([]Route, []netip.Prefix, error) {
	ctx, cancel := context.WithTimeout(context.Background(), refreshTimeout)
	defer cancel()
	return hostRoutes(ctx)
}

// hostRouteReaders are the sources collectHostRoutes reads. The production
// readers are in hostRoutes; tests supply in-memory readers so the collection
// logic does not depend on the IPv4 dump command, procfs or the host's
// interfaces.
type hostRouteReaders struct {
	// ipv4Dump returns the output of `ip -4 -o route show table all`.
	ipv4Dump func(context.Context) ([]byte, error)
	// ipv4RuleDump returns the output of `ip -4 -o rule show`.
	ipv4RuleDump func(context.Context) ([]byte, error)
	// ipv6Routes opens the /proc/net/ipv6_route table. An error that matches
	// os.ErrNotExist means the host has no IPv6 routing table.
	ipv6Routes func() (io.ReadCloser, error)
	// interfacePrefixes lists the interface prefixes of the host without the
	// agent's own tap devices.
	interfacePrefixes func() ([]netip.Prefix, error)
}

func hostRoutes(ctx context.Context) ([]Route, []netip.Prefix, error) {
	return collectHostRoutes(ctx, hostRouteReaders{
		// Call through the variable on every read: tests replace ipRouteDump.
		ipv4Dump:     func(ctx context.Context) ([]byte, error) { return ipRouteDump(ctx) },
		ipv4RuleDump: ipRuleDump,
		ipv6Routes: func() (io.ReadCloser, error) {
			return os.Open("/proc/net/ipv6_route")
		},
		interfacePrefixes: func() ([]netip.Prefix, error) {
			return InterfacePrefixes(func(name string) bool { return strings.HasPrefix(name, TapPrefix) })
		},
	})
}

// collectHostRoutes reads routes of every IPv4 table and the IPv6 routes,
// together with the interface and policy routing prefixes. A missing IPv6
// route table is tolerated. Other read or parse failures are returned.
func collectHostRoutes(ctx context.Context, readers hostRouteReaders) ([]Route, []netip.Prefix, error) {
	dump, err := readers.ipv4Dump(ctx)
	if err != nil {
		return nil, nil, err
	}
	routes, err := ParseIPRouteShow(bytes.NewReader(dump))
	if err != nil {
		return nil, nil, err
	}
	ruleDump, err := readers.ipv4RuleDump(ctx)
	if err != nil {
		return nil, nil, err
	}
	lookups, err := parseIPRuleShow(bytes.NewReader(ruleDump))
	if err != nil {
		return nil, nil, err
	}
	policyPrefixes := policyRoutePrefixes(routes, lookups)
	f, err := readers.ipv6Routes()
	switch {
	case errors.Is(err, os.ErrNotExist):
	case err != nil:
		return nil, nil, err
	default:
		rs, err := ParseProcIPv6Route(f)
		f.Close()
		if err != nil {
			return nil, nil, err
		}
		routes = append(routes, rs...)
	}
	onLink, err := readers.interfacePrefixes()
	if err != nil {
		return nil, nil, err
	}
	return routes, append(onLink, policyPrefixes...), nil
}

// Refresh recomputes the ruleset from the host routes and the current DNS
// assignments of the attached sandboxes. It applies a changed ruleset or
// reapplies it when it cannot confirm that the table exists.
// Concurrent calls run one after the other, so the ruleset of the call that
// read the routes last is the one that stays applied.
func (m *Manager) Refresh() error {
	return m.refreshPolicy(context.Background(), refreshDirect)
}

func (m *Manager) refreshPolicy(ctx context.Context, mode refreshMode) error {
	if m.beforeRefreshLock != nil {
		m.beforeRefreshLock()
	}
	select {
	case m.refreshGate <- struct{}{}:
		defer func() { <-m.refreshGate }()
	case <-ctx.Done():
		return ctx.Err()
	}
	ctx, cancel := context.WithTimeout(ctx, refreshTimeout)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return err
	}
	m.mu.Lock()
	// Check eligibility and capture the generation together. A tick that
	// waited for another refresh may enter after device removal cleaned up.
	if mode == refreshPeriodic {
		if len(m.attached) == 0 {
			if m.attaching > 0 {
				m.mu.Unlock()
				return nil
			}
			if m.cleanupPending {
				defer m.mu.Unlock()
				return m.cleanupHostLocked()
			}
			snapshot, err := m.forwarding.load()
			if snapshot == nil || err != nil {
				m.mu.Unlock()
				return err
			}
		}
		m.refreshDNSLocked()
	}
	cleanups := m.cleanups
	m.mu.Unlock()
	routes, prefixes, routeErr := m.hostRoutes(ctx)
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.cleanups != cleanups {
		// CleanupHost deleted the table while this refresh read the routes.
		// It runs only without attached sandboxes, and the next Attach
		// applies the table with its own refresh.
		m.logger.Debug("network policy refresh skipped after host clean-up")
		return nil
	}
	snapshot, err := m.forwarding.load()
	if err != nil {
		return errors.Join(routeErr, err)
	}
	release := snapshot != nil && m.idleLocked()
	if release {
		// Turn forwarding off even if the route read failed. Keep the
		// guard and snapshot until the policy can be replaced.
		if err := m.forwarding.restore(m.logger, snapshot); err != nil {
			return errors.Join(routeErr, err)
		}
	}
	if routeErr != nil {
		return routeErr
	}
	var guard string
	if snapshot != nil && !release {
		guard, err = m.forwarding.guard(snapshot)
		if err != nil {
			return err
		}
	}
	v4, v6 := Blocked(routes, prefixes)
	assignments := make([]TapGateway, 0, len(m.gateways))
	for _, g := range m.gateways {
		assignments = append(assignments, g)
	}
	// Every owned attach applies the guard before writing ip_forward,
	// even when another refresh has applied the staged assignment.
	if err := m.applyPolicyLocked(ctx, v4, v6, assignments, guard, snapshot != nil && m.attaching > 0); err != nil {
		return err
	}
	if release {
		return m.forwarding.clear()
	}
	return nil
}

func (m *Manager) idleLocked() bool {
	return len(m.attached) == 0 && m.attaching == 0
}

func (m *Manager) applyPolicyLocked(ctx context.Context, v4, v6 []netip.Prefix, assignments []TapGateway, guard string, force bool) error {
	rules := ruleset(v4, v6, assignments, guard)
	if rules == m.rules && !force {
		if m.rules == "" {
			return nil
		}
		state, err := m.tableState(ctx)
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ctxErr
		}
		switch state {
		case nftTablePresent:
			return nil
		case nftTableAbsent:
			m.logger.Error("network policy table missing; reapplying", "table", TableName, "attached_sandboxes", len(m.attached))
		case nftTableUnknown:
			m.logger.Warn("network policy table check failed; reapplying", "table", TableName, "error", err)
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := m.applyRules(ctx, rules); err != nil {
		if ctx.Err() != nil || errors.Is(err, exec.ErrWaitDelay) {
			// nft may have committed before its exit became uncertain.
			// Force the next refresh to apply its rules even if they match
			// the last successful ruleset.
			m.rules = ""
		}
		return err
	}
	m.rules = rules
	m.logger.Info("network policy applied", "blocked_ipv4_prefixes", len(v4), "blocked_ipv6_prefixes", len(v6), "dns_assignments", len(assignments), "ipv4_forwarding_guard", guard != "")
	return nil
}

// HoldLink reserves the link with the given index for a sandbox whose memory
// state is saved. It succeeds when the sandbox is attached with that link or
// holds it already, or when the link is free. The reservation survives Detach.
// The next Attach of the sandbox uses the link, and ReleaseLink ends the
// reservation.
func (m *Manager) HoldLink(sandboxID string, index int) error {
	if _, err := LinkFor(index); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if held, ok := m.held[sandboxID]; ok && held == index {
		return nil
	}
	if a := m.attached[sandboxID]; m.used[index] && (a == nil || a.link.Index != index) {
		return fmt.Errorf("netpolicy: link %d of sandbox %s is in use", index, sandboxID)
	}
	m.used[index] = true
	m.held[sandboxID] = index
	return nil
}

// ReleaseLink ends the reservation of HoldLink. The link of an attached
// sandbox stays in use until Detach. The link of a detached sandbox also stays
// in use while its tap device may still exist, for example after a failed
// deletion (the agent has no retry for it; CleanupHost removes the device at
// the next agent start) or while Detach still removes the device, which then
// releases the link.
func (m *Manager) ReleaseLink(sandboxID string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	index, ok := m.held[sandboxID]
	if !ok {
		return
	}
	delete(m.held, sandboxID)
	if m.attached[sandboxID] != nil {
		return
	}
	// The lookup runs under mu, so that no Attach gets the index in between.
	if tap := TapName(index); m.tapExists(tap) {
		m.logger.Info("released link stays reserved while its tap device may exist", "sandbox_id", sandboxID, "tap", tap)
		return
	}
	delete(m.used, index)
}

// TapMAC returns the MAC address of the tap device of a link. It is locally
// administered and follows from the link index, so a guest whose memory state
// was restored on the same link still knows the address of its gateway.
func TapMAC(linkIndex int) net.HardwareAddr {
	return net.HardwareAddr{0x02, 0x6f, 0x73, 0x67, byte(linkIndex >> 8), byte(linkIndex)}
}

// Attach creates the tap device of an OUTBOUND sandbox, applies the
// policy and starts its DNS forwarder. Cancellation ends setup but gives
// rollback its own time to remove any resources already created. A sandbox
// that holds a link (HoldLink) gets that link, and every other sandbox gets
// the lowest free one.
func (m *Manager) Attach(ctx context.Context, sandboxID string) (Link, string, error) {
	return m.AttachForUser(ctx, sandboxID, 0)
}

func (m *Manager) AttachForUser(ctx context.Context, sandboxID string, uid int) (Link, string, error) {
	ctx, cancel := context.WithTimeout(ctx, linkSetupTimeout)
	defer cancel()
	// Check the host before any change: no link is reserved and no command
	// runs when a host address lies in the reserved subnet.
	ifaces, err := m.hostInterfaces()
	if err != nil {
		m.logger.Error("network setup failed", "sandbox_id", sandboxID, "error", err)
		return Link{}, "", err
	}
	if err := checkReservedSubnet(ifaces); err != nil {
		m.logger.Error("network setup failed", "sandbox_id", sandboxID, "error", err)
		return Link{}, "", err
	}
	m.mu.Lock()
	if err := ctx.Err(); err != nil {
		m.mu.Unlock()
		return Link{}, "", err
	}
	idx := m.held[sandboxID]
	for i := 1; idx == 0 && i < 1<<14; i++ {
		if !m.used[i] {
			idx = i
		}
	}
	if idx == 0 {
		m.mu.Unlock()
		return Link{}, "", errNoLinks
	}
	m.attaching++
	owned, acquireErr := m.forwarding.acquire()
	if acquireErr == nil {
		m.used[idx] = true
	}
	m.mu.Unlock()
	link, _ := LinkFor(idx)
	tap := TapName(idx)
	// staged is true once this sandbox's DNS assignment is in m.gateways.
	// From then on any refresh may apply it, including a refresh that runs
	// independently of this attach (the periodic poll or another attach), so
	// the ruleset may hold the exception even when this attach's own refresh
	// failed.
	staged := false
	fail := func(err error) (Link, string, error) {
		if cause := ctx.Err(); cause != nil && !errors.Is(err, cause) {
			err = errors.Join(cause, err)
		}
		// A failed attach leaves no DNS exception: unstage the assignment
		// and, when it was staged, apply the ruleset without it. The refresh
		// does nothing when the ruleset never held the exception.
		m.mu.Lock()
		m.attaching--
		if staged {
			delete(m.gateways, tap)
		}
		m.mu.Unlock()
		if staged || owned {
			if rerr := m.refreshAfterRemoval(); rerr != nil {
				m.logger.Error("network policy refresh after failed setup failed", "sandbox_id", sandboxID, "tap", tap, "error", rerr)
				err = errors.Join(err, rerr)
			}
		}
		// The link stays reserved while a tap device with the link address
		// may still exist.
		if acquireErr == nil {
			m.removeTap(sandboxID, tap, idx)
		}
		m.logger.Error("network setup failed", "sandbox_id", sandboxID, "error", err)
		return Link{}, "", err
	}
	if acquireErr != nil {
		return fail(acquireErr)
	}
	_ = m.run(ctx, "ip", "link", "del", tap)
	createTap := []string{"tuntap", "add", "dev", tap, "mode", "tap"}
	if uid != 0 {
		createTap = append(createTap, "user", strconv.Itoa(uid))
	}
	for _, args := range [][]string{
		createTap,
		{"link", "set", tap, "address", TapMAC(idx).String()},
		{"addr", "add", fmt.Sprintf("%s/%d", link.Gateway, link.Bits), "dev", tap},
		{"link", "set", tap, "up"},
	} {
		if err := m.run(ctx, "ip", args...); err != nil {
			return fail(err)
		}
	}
	m.mu.Lock()
	m.gateways[tap] = TapGateway{Tap: tap, Gateway: link.Gateway, Guest: link.Guest}
	staged = true
	m.mu.Unlock()
	if err := m.refresh(ctx, refreshDirect); err != nil {
		return fail(err)
	}
	// Hold the lock from resolver selection through attachment publication.
	// A poll can then never update the existing forwarders and miss a new
	// forwarder that started with an older address.
	m.mu.Lock()
	if err := ctx.Err(); err != nil {
		m.mu.Unlock()
		return fail(err)
	}
	if owned {
		if err := m.forwarding.writeSysctl(ipv4Forwarding, 1); err != nil {
			m.mu.Unlock()
			return fail(fmt.Errorf("netpolicy: enable owned IPv4 forwarding: %w", err))
		}
	}
	dns, err := m.startDNS(netip.AddrPortFrom(link.Gateway, 53), HostResolver(m.resolvConf), m.logger)
	if err != nil {
		m.mu.Unlock()
		return fail(fmt.Errorf("netpolicy: start DNS forwarder: %w", err))
	}
	if err := ctx.Err(); err != nil {
		m.mu.Unlock()
		dns.Close()
		return fail(err)
	}
	m.attached[sandboxID] = &attachment{link: link, tap: tap, dns: dns}
	m.attaching--
	m.mu.Unlock()
	m.logger.Info("network setup finished", "sandbox_id", sandboxID, "tap", tap)
	return link, tap, nil
}

// Detach removes the tap device and DNS forwarder of a sandbox. The link of
// the sandbox stays reserved until the DNS forwarder is closed and the tap
// device is deleted or confirmed absent, so that a concurrent Attach cannot
// receive the same /30 link and gateway address while they exist. The
// teardown runs outside the manager mutex, so other free links serve new
// sandboxes meanwhile.
func (m *Manager) Detach(sandboxID string) {
	m.mu.Lock()
	a, ok := m.attached[sandboxID]
	delete(m.attached, sandboxID)
	if ok {
		delete(m.gateways, a.tap)
	}
	m.mu.Unlock()
	if !ok {
		return
	}
	// Remove the DNS exception of the tap first, so that a reused tap name
	// never inherits a stale gateway rule. Other taps keep their rules.
	if err := m.refreshAfterRemoval(); err != nil {
		m.logger.Error("network policy refresh after detach failed", "sandbox_id", sandboxID, "tap", a.tap, "error", err)
	}
	a.dns.Close()
	m.removeTap(sandboxID, a.tap, a.link.Index)
}

// refreshAfterRemoval bounds both the wait for the refresh gate and the refresh.
func (m *Manager) refreshAfterRemoval() error {
	ctx, cancel := context.WithTimeout(context.Background(), refreshTimeout)
	defer cancel()
	return m.refresh(ctx, refreshDirect)
}

// removeTap deletes a tap device and releases its link index, unless the
// sandbox holds the link for a later restore. When the
// deletion fails and the device may still exist, the index stays reserved
// (the agent has no retry for it; CleanupHost removes the device at the next
// agent start) and the manager logs a warning.
func (m *Manager) removeTap(sandboxID, tap string, idx int) {
	ctx, cancel := context.WithTimeout(context.Background(), tapDeleteTimeout)
	defer cancel()
	err := m.run(ctx, "ip", "link", "del", tap)
	if err != nil && m.tapExists(tap) {
		m.logger.Warn("delete tap device failed", "sandbox_id", sandboxID, "tap", tap, "error", err)
		return
	}
	if err != nil {
		m.logger.Debug("tap device already absent", "sandbox_id", sandboxID, "tap", tap, "error", err)
	}
	m.mu.Lock()
	if m.held[sandboxID] != idx {
		delete(m.used, idx)
	}
	m.mu.Unlock()
}

// refreshDNSLocked updates running forwarders. An unreadable file or an invalid
// nameserver list leaves their upstreams intact.
func (m *Manager) refreshDNSLocked() {
	if upstream := readHostResolver(m.resolvConf); upstream != "" {
		for _, a := range m.attached {
			a.dns.setUpstream(upstream)
		}
	}
}

func (m *Manager) poll(ctx context.Context) {
	if err := m.refresh(ctx, refreshPeriodic); err != nil && ctx.Err() == nil {
		m.logger.Error("network policy refresh failed", "error", err)
	}
}

// Run refreshes DNS and the policy and retries pending forwarding restoration
// every RefreshInterval until ctx ends. The runtime that owns the manager runs
// it for its lifetime.
func (m *Manager) Run(ctx context.Context) {
	t := time.NewTicker(m.interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			m.poll(ctx)
		}
	}
}

// hostCleanupOps are the host operations of CleanupHost; tests replace them
// so that the clean-up runs without root and without touching the host.
type hostCleanupOps struct {
	// listTaps returns the names of the sandbox tap devices of the host.
	listTaps func() ([]string, error)
	// run executes `ip` and `nft`.
	run func(ctx context.Context, name string, args ...string) error
	// tapExists reports whether a tap device may still exist.
	tapExists func(tap string) bool
	// timeout bounds each command of the clean-up; zero means
	// tapDeleteTimeout. Tests shorten it.
	timeout    time.Duration
	forwarding forwardingOps
}

// commandTimeout is the deadline of one clean-up command.
func (o hostCleanupOps) commandTimeout() time.Duration {
	if o.timeout > 0 {
		return o.timeout
	}
	return tapDeleteTimeout
}

// runBounded runs one clean-up command under its own deadline. A command
// that hangs fails with the deadline error instead of blocking the clean-up
// of the remaining resources; timedOut reports that case, which is a failure
// and never "already absent".
func (o hostCleanupOps) runBounded(name string, args ...string) (timedOut bool, err error) {
	ctx, cancel := context.WithTimeout(context.Background(), o.commandTimeout())
	defer cancel()
	err = o.run(ctx, name, args...)
	return err != nil && ctx.Err() != nil, err
}

// listTapDevices returns the names of the interfaces that start with
// TapPrefix.
func listTapDevices() ([]string, error) {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil, err
	}
	var taps []string
	for _, iface := range ifaces {
		if strings.HasPrefix(iface.Name, TapPrefix) {
			taps = append(taps, iface.Name)
		}
	}
	return taps, nil
}

// isNftTableAbsent reports whether a table command failed because the table
// is missing or nft is not installed. Only two failures count: the lookup of
// the nft executable failed (exec.ErrNotFound), or nft ran, exited with a
// failure and printed a missing-table diagnostic on standard error. Any
// other failure is not "absent", in particular a start failure such as a
// script whose interpreter is missing, which os/exec reports with the same
// "no such file or directory" text; an unknown failure keeps the table state
// unknown and is reported by the caller.
func isNftTableAbsent(err error) bool {
	if errors.Is(err, exec.ErrNotFound) {
		return true
	}
	var cmdErr *commandError
	if !errors.As(err, &cmdErr) || !cmdErr.exited {
		return false
	}
	msg := strings.ToLower(cmdErr.stderr)
	return strings.Contains(msg, "no such file or directory") || strings.Contains(msg, "does not exist")
}

// CleanupHost restores owned IPv4 forwarding and deletes sandbox tap devices
// and the agent's nftables table for an agent start (the VMs ended with the previous process), for
// the device removal (see Manager.CleanupHost) and for `ownsand-agent
// reset`. It attempts every resource even when an earlier
// one fails, logs each failure with its operation and resource, and returns
// the failures joined (nil when every resource is deleted or was already
// absent, so a retry after a partial failure succeeds once the remaining
// resources are removable). The agent start treats the error as best effort;
// reset reports it. Each command runs under its own deadline
// (tapDeleteTimeout), so a hung `ip` or `nft` fails that resource and the
// clean-up goes on with the next one.
func CleanupHost(logger *slog.Logger) error {
	return cleanupHost(logger, hostCleanupOps{
		listTaps: listTapDevices, run: run, tapExists: tapDeviceExists, forwarding: hostForwardingOps(),
	})
}

// errAttached reports a host clean-up while sandboxes are attached or attaching.
var errAttached = errors.New("netpolicy: sandboxes are attached or attaching")

// CleanupHost is the package CleanupHost through the host operations of the
// manager, for a manager without attached sandboxes: the agent start and the
// device removal after it deleted every sandbox. A removed agent exits for
// good, so the clean-up of the next agent start would never run. It also
// forgets the applied ruleset, so that a later Attach applies the table
// again, and makes a refresh that is in flight apply nothing (see
// Manager.cleanups). With attached or attaching sandboxes it returns an error.
func (m *Manager) CleanupHost() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.idleLocked() {
		return errAttached
	}
	return m.cleanupHostLocked()
}

func (m *Manager) cleanupHostLocked() error {
	m.rules = ""
	m.cleanups++
	err := cleanupHost(m.logger, hostCleanupOps{
		listTaps: m.listTaps, run: m.run, tapExists: m.tapExists, forwarding: m.forwarding,
	})
	m.cleanupPending = false
	if err != nil {
		snapshot, markerErr := m.forwarding.load()
		m.cleanupPending = snapshot != nil || markerErr != nil
	}
	return err
}

func cleanupHost(logger *slog.Logger, ops hostCleanupOps) error {
	var errs []error
	taps, err := ops.listTaps()
	if err != nil {
		logger.Warn("list tap devices failed", "operation", "list_taps", "error", err)
		errs = append(errs, fmt.Errorf("list tap devices: %w", err))
	}
	for _, tap := range taps {
		timedOut, err := ops.runBounded("ip", "link", "del", tap)
		switch {
		case err == nil:
		case !timedOut && !ops.tapExists(tap):
			logger.Debug("tap device already absent", "operation", "delete_tap", "tap", tap, "error", err)
		default:
			logger.Warn("delete stale tap device failed", "operation", "delete_tap", "tap", tap, "error", err)
			errs = append(errs, fmt.Errorf("delete tap device %s: %w", tap, err))
		}
	}
	snapshot, restoreErr := ops.forwarding.load()
	if restoreErr == nil && snapshot != nil {
		restoreErr = ops.forwarding.restore(logger, snapshot)
	}
	if restoreErr != nil {
		logger.Error("restore IPv4 forwarding failed", "operation", "restore_forwarding", "error", restoreErr)
		return errors.Join(append(errs, restoreErr)...)
	}
	if timedOut, err := ops.runBounded("nft", "delete", "table", "inet", TableName); err != nil {
		if !timedOut && isNftTableAbsent(err) {
			logger.Debug("nftables table already absent", "operation", "delete_nft_table", "table", TableName, "error", err)
		} else {
			logger.Warn("delete nftables table failed", "operation", "delete_nft_table", "table", TableName, "error", err)
			errs = append(errs, fmt.Errorf("delete nftables table inet %s: %w", TableName, err))
			return errors.Join(errs...)
		}
	}
	if snapshot != nil {
		if err := ops.forwarding.clear(); err != nil {
			logger.Error("remove IPv4 forwarding marker failed", "operation", "clear_forwarding_marker", "error", err)
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}
