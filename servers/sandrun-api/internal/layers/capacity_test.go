// SPDX-License-Identifier: FSL-1.1-ALv2

package layers_test

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5/pgxpool"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/protos/delino/ownsand/v1/ownsandv1connect"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandrun-api/internal/api"
	appwire "github.com/delinoio/mono/servers/sandrun-api/internal/app"
	"github.com/delinoio/mono/servers/sandrun-api/internal/db"
	"github.com/delinoio/mono/servers/sandrun-api/internal/devsession"
	"github.com/delinoio/mono/servers/sandrun-api/internal/layers"
	"github.com/delinoio/mono/servers/sandrun-api/internal/ownsandclient"
	"github.com/delinoio/mono/servers/sandrun-api/internal/ownsandclient/ownsandfake"
	"github.com/delinoio/mono/servers/sandrun-api/internal/testenv"
)

func TestGetCapacityHostLoad(t *testing.T) {
	t.Parallel()
	w := newWorkWorld(t, devsession.Timing{})
	at := timestamppb.Now()
	w.fake.SetDevices(w.osOrg,
		&ownsandv1.Device{DeviceId: "paused", NewWorkPaused: true, HostLoad: &ownsandv1.DeviceHostLoad{CpuBusyPerMille: proto.Uint32(0), AvailableMemoryMib: proto.Int64(4096), SampleTime: at}},
		&ownsandv1.Device{DeviceId: "partial", HostLoad: &ownsandv1.DeviceHostLoad{AvailableMemoryMib: proto.Int64(0), SampleTime: at}},
		&ownsandv1.Device{DeviceId: "unknown"})
	resp, err := w.env.User(w.org.Member).Work.GetCapacity(t.Context(), connect.NewRequest(&sandrunv1.GetCapacityRequest{OrganizationId: w.org.ID}))
	if err != nil {
		t.Fatal(err)
	}
	devices := resp.Msg.GetDevices()
	if len(devices) != 3 || !devices[0].GetNewWorkPaused() || devices[1].GetNewWorkPaused() ||
		!proto.Equal(devices[0].GetHostLoad(), &sandrunv1.DeviceHostLoad{CpuBusyPerMille: proto.Uint32(0), AvailableMemoryMib: proto.Int64(4096), SampleTime: at}) ||
		!proto.Equal(devices[1].GetHostLoad(), &sandrunv1.DeviceHostLoad{AvailableMemoryMib: proto.Int64(0), SampleTime: at}) || devices[2].GetHostLoad() != nil {
		t.Fatalf("unexpected capacity readings: %v", devices)
	}
}

func TestGetCapacityEffectiveVCPULimit(t *testing.T) {
	t.Parallel()
	w := newWorkWorld(t, devsession.Timing{})
	// A nonzero value at retired tag 11 must not override a zero limit.
	obsolete := &ownsandv1.Device{}
	if err := proto.Unmarshal([]byte{11 << 3, 16}, obsolete); err != nil {
		t.Fatal(err)
	}
	obsolete.DeviceId = "legacy-limit"
	w.fake.SetDevices(w.osOrg,
		obsolete,
		&ownsandv1.Device{DeviceId: "exact-limit", EffectiveVcpuLimitCount: math.MaxInt32 + 1},
		&ownsandv1.Device{DeviceId: "zero-limit"},
	)
	work := w.env.User(w.org.Member).Work
	resp, err := work.GetCapacity(t.Context(), connect.NewRequest(&sandrunv1.GetCapacityRequest{OrganizationId: w.org.ID}))
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]int64{"legacy-limit": 0, "exact-limit": math.MaxInt32 + 1, "zero-limit": 0}
	if len(resp.Msg.GetDevices()) != len(want) {
		t.Fatalf("GetCapacity returned %d devices, want %d", len(resp.Msg.GetDevices()), len(want))
	}
	for _, device := range resp.Msg.GetDevices() {
		id := device.GetOwnsandDeviceId()
		limit, ok := want[id]
		if !ok {
			t.Errorf("GetCapacity returned unexpected device %q", id)
			continue
		}
		if got := device.GetEffectiveVcpuLimit(); got != limit {
			t.Errorf("effective vCPU limit for %q = %d, want %d", id, got, limit)
		}
		delete(want, id)
	}
}

// TestGetCapacityOmitsRemovedDevices checks that a device that OwnSand removed
// has no capacity entry, because the OwnSand listing omits removed devices.
func TestGetCapacityOmitsRemovedDevices(t *testing.T) {
	t.Parallel()
	w := newWorkWorld(t, devsession.Timing{})
	w.fake.SetDevices(w.osOrg,
		&ownsandv1.Device{DeviceId: "online", State: ownsandv1.DeviceState_DEVICE_STATE_ONLINE},
		&ownsandv1.Device{DeviceId: "removed", State: ownsandv1.DeviceState_DEVICE_STATE_REMOVED},
		&ownsandv1.Device{DeviceId: "offline", State: ownsandv1.DeviceState_DEVICE_STATE_OFFLINE},
	)
	work := w.env.User(w.org.Member).Work
	resp, err := work.GetCapacity(t.Context(), connect.NewRequest(&sandrunv1.GetCapacityRequest{OrganizationId: w.org.ID}))
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, device := range resp.Msg.GetDevices() {
		got = append(got, device.GetOwnsandDeviceId())
	}
	slices.Sort(got)
	if want := []string{"offline", "online"}; !slices.Equal(got, want) {
		t.Errorf("GetCapacity returned devices %v, want %v", got, want)
	}
}

// withCapacityCountSession gives the application pool its own connections that
// resolve count(*) to the test aggregate in public and that sort-aggregate
// groups. Startup parameters apply to every connection of that pool and
// override both a database default and a search_path in the test database URL.
// The pool in Env.DB keeps the unmodified connections for fixture reads and
// writes. The option stores the application pool in app, so that the test can
// reset it: a connection caches the plan of the query it already ran, and that
// plan keeps the aggregate it resolved before the test aggregate existed.
func withCapacityCountSession(t testing.TB, app **pgxpool.Pool) testenv.Option {
	t.Helper()
	return func(o *appwire.Options) {
		t.Helper()
		cfg := o.DB.Pool.Config()
		cfg.ConnConfig.RuntimeParams["search_path"] = "public, pg_catalog"
		cfg.ConnConfig.RuntimeParams["enable_hashagg"] = "off"
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()
		pool, err := pgxpool.NewWithConfig(ctx, cfg)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(pool.Close)
		if err := pool.Ping(ctx); err != nil {
			t.Fatal(err)
		}
		*app = pool
		o.DB = &db.DB{Pool: pool}
	}
}

func TestGetCapacityRunnerCounts(t *testing.T) {
	t.Parallel()
	fake := ownsandfake.New()
	var appPool *pgxpool.Pool
	w := newWorkWorldWithOptions(t, fake, layers.Options{OwnSand: fake}, withCapacityCountSession(t, &appPool))
	ctx := t.Context()
	w.fake.SetDevices(w.osOrg,
		&ownsandv1.Device{DeviceId: "device-0", Name: "linux-box", State: ownsandv1.DeviceState_DEVICE_STATE_ONLINE,
			HostOs: ownsandv1.HostOs_HOST_OS_LINUX, Arch: ownsandv1.Arch_ARCH_AMD64, EffectiveVcpuLimitCount: 24,
			Limits:     &ownsandv1.DeviceLimits{VcpuCount: 16, MemoryMib: 32768, DiskGib: 500, VcpuOvercommitPercent: 150},
			Allocation: &ownsandv1.DeviceAllocation{VcpuTotalCount: proto.Int64(4), MemoryMib: 8192, DiskGib: 100}},
		&ownsandv1.Device{DeviceId: "device-1", Name: "mac-box", State: ownsandv1.DeviceState_DEVICE_STATE_OFFLINE,
			HostOs: ownsandv1.HostOs_HOST_OS_MACOS, Arch: ownsandv1.Arch_ARCH_ARM64,
			Allocation: &ownsandv1.DeviceAllocation{MacosGuestCount: 2}})
	client, _, err := w.l.Links.Client(ctx, w.org.ID)
	if err != nil {
		t.Fatal(err)
	}
	sandbox, err := client.CreateSandbox(ctx, &ownsandv1.CreateSandboxRequest{IdempotencyKey: api.NewID()})
	if err != nil {
		t.Fatal(err)
	}
	profileID := w.createProfile(t, devProfileProto("linux-dev", 0, 0))
	busy := sandrunv1.RunnerState_RUNNER_STATE_BUSY
	waiting := sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK
	pool := w.env.DB.Pool
	for _, runner := range []struct {
		device string
		state  sandrunv1.RunnerState
	}{
		{"device-0", busy},
		{"device-0", busy},
		{"device-1", waiting},
	} {
		if _, err := pool.Exec(ctx, `INSERT INTO runners (runner_id, organization_id, runner_profile_id, kind, guest_os, state,
			idempotency_key, create_request, ownsand_sandbox_id, ownsand_device_id, create_time, update_time)
			VALUES ($1, $2, $3, $4, $5, $6, $1, '', $7, $8, now(), now())`,
			api.NewID(), w.org.ID, profileID, int16(sandrunv1.WorkloadKind_WORKLOAD_KIND_DEV_SESSION),
			int16(sandrunv1.GuestOs_GUEST_OS_LINUX), int16(runner.state), sandbox.GetSandboxId(), runner.device); err != nil {
			t.Fatal(err)
		}
	}

	work := w.env.User(w.org.Member).Work
	want := &sandrunv1.GetCapacityResponse{Devices: []*sandrunv1.DeviceCapacity{
		{OwnsandDeviceId: "device-0", Name: "linux-box", State: sandrunv1.DeviceState_DEVICE_STATE_ONLINE,
			HostOs: "LINUX", Arch: "AMD64", EffectiveVcpuLimit: 24,
			Limits:     &sandrunv1.DeviceLimits{VcpuCount: 16, MemoryMib: 32768, DiskGib: 500, VcpuOvercommitPercent: 150},
			Allocation: &sandrunv1.DeviceAllocation{VcpuCount: 4, MemoryMib: 8192, DiskGib: 100},
			Runners:    []*sandrunv1.RunnerStateCount{{State: busy, Count: 2}}},
		{OwnsandDeviceId: "device-1", Name: "mac-box", State: sandrunv1.DeviceState_DEVICE_STATE_OFFLINE,
			HostOs: "MACOS", Arch: "ARM64", Limits: &sandrunv1.DeviceLimits{},
			Allocation: &sandrunv1.DeviceAllocation{MacosGuestCount: 2},
			Runners:    []*sandrunv1.RunnerStateCount{{State: waiting, Count: 1}}},
	}}
	checkCapacity := func(t *testing.T) {
		t.Helper()
		resp, err := work.GetCapacity(t.Context(), connect.NewRequest(&sandrunv1.GetCapacityRequest{OrganizationId: w.org.ID}))
		if err != nil {
			t.Fatal(err)
		}
		if !proto.Equal(resp.Msg, want) {
			t.Fatalf("GetCapacity returned %v, want %v", resp.Msg, want)
		}
	}
	t.Run("healthy", checkCapacity)

	// Run the real query with a test aggregate that fails on a selected group.
	// Sorted aggregation can send the first group's row before processing the second.
	if _, err := pool.Exec(ctx, `
		CREATE TABLE capacity_count_failure (group_size bigint);
		INSERT INTO capacity_count_failure VALUES (0);
		CREATE FUNCTION capacity_count_result(total bigint) RETURNS bigint LANGUAGE plpgsql STABLE AS $$
		BEGIN
			IF EXISTS (SELECT 1 FROM capacity_count_failure WHERE group_size = total) THEN
				RAISE EXCEPTION 'injected capacity count failure';
			END IF;
			RETURN total;
		END;
		$$;
		CREATE AGGREGATE public.count(*) (
			SFUNC = pg_catalog.int8inc, STYPE = bigint, INITCOND = '0', FINALFUNC = capacity_count_result
		);`); err != nil {
		t.Fatal(err)
	}
	appPool.Reset()
	for _, tc := range []struct {
		name      string
		groupSize int64
	}{
		{"error before first row", 2},
		{"error after first row", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := pool.Exec(t.Context(), "UPDATE capacity_count_failure SET group_size = $1", tc.groupSize); err != nil {
				t.Fatal(err)
			}
			resp, err := work.GetCapacity(t.Context(), connect.NewRequest(&sandrunv1.GetCapacityRequest{OrganizationId: w.org.ID}))
			if resp != nil || connect.CodeOf(err) != connect.CodeInternal {
				t.Fatalf("GetCapacity returned %v, %v, want nil response and internal error", resp, err)
			}
		})
	}
	if _, err := pool.Exec(ctx, "UPDATE capacity_count_failure SET group_size = 0"); err != nil {
		t.Fatal(err)
	}
	t.Run("recovered", checkCapacity)
}

const capacityKeyRejected = "OwnSand rejected the API key used for this capacity request."

type capacityListDevicesFactory struct {
	*ownsandfake.Fake
	beforeList func(context.Context, string) error
}

func (f capacityListDevicesFactory) New(orgID, key string) (ownsandclient.Client, error) {
	client, err := f.Fake.New(orgID, key)
	if err != nil {
		return nil, err
	}
	return capacityListDevicesClient{Client: client, beforeList: func(ctx context.Context) error {
		return f.beforeList(ctx, key)
	}}, nil
}

type capacityListDevicesClient struct {
	ownsandclient.Client
	beforeList func(context.Context) error
}

func (c capacityListDevicesClient) ListDevices(ctx context.Context) ([]*ownsandv1.Device, error) {
	if err := c.beforeList(ctx); err != nil {
		return nil, err
	}
	return c.Client.ListDevices(ctx)
}

func TestGetCapacityDelegatedRunnerCounts(t *testing.T) {
	t.Parallel()
	w := newWorkWorld(t, devsession.Timing{})
	// The workers would fail the seeded runners: their requests are missing
	// and their sandbox IDs are empty, so the runner driver ends them.
	// GetCapacity only reads the link and the runner table.
	w.env.StopBackground()
	w.fake.SetDevices(w.osOrg,
		&ownsandv1.Device{DeviceId: "device-0", State: ownsandv1.DeviceState_DEVICE_STATE_ONLINE},
		&ownsandv1.Device{DeviceId: "device-1", State: ownsandv1.DeviceState_DEVICE_STATE_ONLINE})
	profileID := w.createProfile(t, devProfileProto("linux-dev", 0, 0))
	pool := w.env.DB.Pool
	seed := func(device string, state sandrunv1.RunnerState, requestID any, delegated bool) {
		t.Helper()
		id := api.NewID()
		if _, err := pool.Exec(t.Context(), `INSERT INTO runners (runner_id, organization_id, runner_profile_id, kind, guest_os, state,
			request_id, idempotency_key, create_request, ownsand_device_id, create_time, update_time)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $1, '', $8, now(), now())`,
			id, w.org.ID, profileID, int16(sandrunv1.WorkloadKind_WORKLOAD_KIND_DEV_SESSION),
			int16(sandrunv1.GuestOs_GUEST_OS_LINUX), int16(state), requestID, device); err != nil {
			t.Fatal(err)
		}
		if delegated {
			if _, err := pool.Exec(t.Context(), `UPDATE runners SET request_delegated = true WHERE runner_id = $1`, id); err != nil {
				t.Fatal(err)
			}
		}
	}
	busy := sandrunv1.RunnerState_RUNNER_STATE_BUSY
	warm := sandrunv1.RunnerState_RUNNER_STATE_WARM
	waiting := sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK
	seed("device-0", busy, nil, false)
	seed("device-0", busy, api.NewID(), true)
	seed("device-0", warm, api.NewID(), false)
	seed("device-1", waiting, api.NewID(), true)

	resp, err := w.env.User(w.org.Member).Work.GetCapacity(t.Context(), connect.NewRequest(&sandrunv1.GetCapacityRequest{OrganizationId: w.org.ID}))
	if err != nil {
		t.Fatal(err)
	}
	wantRunners := map[string][]*sandrunv1.RunnerStateCount{
		"device-0": {{State: warm, Count: 1}, {State: busy, Count: 2}},
		"device-1": {{State: waiting, Count: 1}},
	}
	wantDelegated := map[string][]*sandrunv1.RunnerStateCount{
		"device-0": {{State: warm, Count: 1}, {State: busy, Count: 1}},
		"device-1": {{State: waiting, Count: 1}},
	}
	devices := resp.Msg.GetDevices()
	if len(devices) != len(wantRunners) {
		t.Fatalf("GetCapacity returned %d devices, want %d", len(devices), len(wantRunners))
	}
	for _, device := range devices {
		id := device.GetOwnsandDeviceId()
		if !proto.Equal(&sandrunv1.DeviceCapacity{Runners: device.GetRunners()}, &sandrunv1.DeviceCapacity{Runners: wantRunners[id]}) {
			t.Errorf("runners of %q = %v, want %v", id, device.GetRunners(), wantRunners[id])
		}
		if !proto.Equal(&sandrunv1.DeviceCapacity{DelegatedRunners: device.GetDelegatedRunners()}, &sandrunv1.DeviceCapacity{DelegatedRunners: wantDelegated[id]}) {
			t.Errorf("delegated runners of %q = %v, want %v", id, device.GetDelegatedRunners(), wantDelegated[id])
		}
		delete(wantRunners, id)
		delete(wantDelegated, id)
	}
	if len(wantRunners) != 0 || len(wantDelegated) != 0 {
		t.Fatalf("GetCapacity omitted devices: runners %v, delegated %v", wantRunners, wantDelegated)
	}
}

// TestGetCapacityCallerDeadline checks that an expired deadline of the caller's
// own request is the caller's deadline_exceeded status. The "deadline
// exceeded" case of the upstream error test covers the control: a provider
// deadline while the request is still live stays unavailable.
func TestGetCapacityCallerDeadline(t *testing.T) {
	t.Parallel()
	fake := ownsandfake.New()
	entered := make(chan struct{})
	release := releaseOnCleanup(t)
	// Linking the organization also calls ListDevices. Only the GetCapacity
	// call below is held.
	var hold atomic.Bool
	factory := capacityListDevicesFactory{Fake: fake, beforeList: func(ctx context.Context, _ string) error {
		if !hold.Load() {
			return nil
		}
		close(entered)
		// Hold until the Connect-Timeout-Ms deadline ends the request context,
		// then report it as a Connect deadline_exceeded error, as the SDK does.
		select {
		case <-ctx.Done():
			return connect.NewError(connect.CodeDeadlineExceeded, ctx.Err())
		case <-release:
			return connect.NewError(connect.CodeAborted, errors.New("the fixture released ListDevices before the deadline ended the request"))
		}
	}}
	w := newWorkWorldWithProvider(t, devsession.Timing{}, fake, factory)
	// The client timeout is the fixture's own bound. It is longer than the
	// header deadline, so the header is the only deadline the handler sees.
	member := w.env.BearerWithTimeout(testenv.UserTokenPrefix+w.org.Member, 10*time.Second)
	req := connect.NewRequest(&sandrunv1.GetCapacityRequest{OrganizationId: w.org.ID})
	req.Header().Set("Connect-Timeout-Ms", "500")
	hold.Store(true)
	_, err := member.Work.GetCapacity(t.Context(), req)
	select {
	case <-entered:
	default:
		t.Fatal("GetCapacity did not reach ListDevices")
	}
	assertCapacityError(t, err, connect.CodeDeadlineExceeded, "request deadline exceeded")
	assertCapacityLinkState(t, w, sandrunv1.OwnSandLinkState_OWN_SAND_LINK_STATE_ACTIVE)
}

func TestGetCapacityRejectsOldKeyAfterReplacement(t *testing.T) {
	t.Parallel()
	fake := ownsandfake.New()
	started := make(chan struct{}, 1)
	release := make(chan struct{})
	var gateOldKey atomic.Bool
	factory := capacityListDevicesFactory{Fake: fake, beforeList: func(ctx context.Context, key string) error {
		if key != ownsandKey('a') || !gateOldKey.CompareAndSwap(true, false) {
			return nil
		}
		started <- struct{}{}
		select {
		case <-release:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}}
	w := newWorkWorldWithProvider(t, devsession.Timing{}, fake, factory)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	member := w.env.User(w.org.Member)
	getCapacity := func() (*connect.Response[sandrunv1.GetCapacityResponse], error) {
		return member.Work.GetCapacity(ctx, connect.NewRequest(&sandrunv1.GetCapacityRequest{OrganizationId: w.org.ID}))
	}

	done := make(chan error, 1)
	gateOldKey.Store(true)
	go func() {
		_, err := getCapacity()
		done <- err
	}()
	select {
	case <-started:
	case err := <-done:
		t.Fatalf("capacity request finished before OwnSand key replacement: %v", err)
	case <-ctx.Done():
		t.Fatal("capacity request did not reach OwnSand")
	}

	fake.AddOrg(w.osOrg, ownsandKey('b'))
	fake.SetDevices(w.osOrg, &ownsandv1.Device{DeviceId: "replacement-device"})
	if _, err := w.setLink(w.org.Admin, w.osOrg, ownsandKey('b')); err != nil {
		t.Fatal(err)
	}
	close(release)

	select {
	case err := <-done:
		assertCapacityError(t, err, connect.CodeFailedPrecondition, capacityKeyRejected)
	case <-ctx.Done():
		t.Fatal("capacity request did not return after key replacement")
	}
	assertCapacityLinkState(t, w, sandrunv1.OwnSandLinkState_OWN_SAND_LINK_STATE_ACTIVE)
	resp, err := getCapacity()
	if err != nil {
		t.Fatal(err)
	}
	if devices := resp.Msg.GetDevices(); len(devices) != 1 || devices[0].GetOwnsandDeviceId() != "replacement-device" {
		t.Fatalf("capacity with replacement key returned %v", devices)
	}
}

func TestGetCapacityOwnSandErrors(t *testing.T) {
	t.Parallel()
	active := sandrunv1.OwnSandLinkState_OWN_SAND_LINK_STATE_ACTIVE
	invalid := sandrunv1.OwnSandLinkState_OWN_SAND_LINK_STATE_INVALID
	const unavailable = "OwnSand is unavailable; try again"
	for _, tc := range []struct {
		name        string
		upstream    connect.Code
		wantCode    connect.Code
		wantMessage string
		wantState   sandrunv1.OwnSandLinkState
		failWrite   bool
	}{
		{"current key rejected", connect.CodeUnauthenticated, connect.CodeFailedPrecondition, capacityKeyRejected, invalid, false},
		{"invalidation write fails", connect.CodeUnauthenticated, connect.CodeFailedPrecondition, capacityKeyRejected, active, true},
		{"unavailable", connect.CodeUnavailable, connect.CodeUnavailable, unavailable, active, false},
		{"deadline exceeded", connect.CodeDeadlineExceeded, connect.CodeUnavailable, unavailable, active, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fake := ownsandfake.New()
			var injectError atomic.Bool
			factory := capacityListDevicesFactory{Fake: fake, beforeList: func(context.Context, string) error {
				if injectError.Load() {
					return connect.NewWireError(tc.upstream, errors.New("injected ListDevices error"))
				}
				return nil
			}}
			w := newWorkWorldWithProvider(t, devsession.Timing{}, fake, factory)
			if tc.failWrite {
				// Let the link stay readable while PostgreSQL rejects the INVALID state.
				query := fmt.Sprintf("ALTER TABLE ownsand_links ADD CONSTRAINT reject_invalidation CHECK (state <> %d)", invalid)
				if _, err := w.env.DB.Pool.Exec(t.Context(), query); err != nil {
					t.Fatal(err)
				}
			}
			injectError.Store(true)
			_, err := w.env.User(w.org.Member).Work.GetCapacity(t.Context(), connect.NewRequest(&sandrunv1.GetCapacityRequest{
				OrganizationId: w.org.ID,
			}))
			assertCapacityError(t, err, tc.wantCode, tc.wantMessage)
			assertCapacityLinkState(t, w, tc.wantState)
			if tc.failWrite && !strings.Contains(w.env.Logs.String(), `"msg":"ownsand_link_invalidate_failed"`) {
				t.Fatal("missing warning for failed OwnSand link invalidation")
			}
		})
	}
}

func TestGetCapacityOwnSandHTTPResponses(t *testing.T) {
	t.Parallel()
	const unavailable = "OwnSand is unavailable; try again"
	const diagnostic = "upstream capacity diagnostic"
	const deviceID = "capacity-device"
	key := ownsandKey('a')
	active := sandrunv1.OwnSandLinkState_OWN_SAND_LINK_STATE_ACTIVE
	invalid := sandrunv1.OwnSandLinkState_OWN_SAND_LINK_STATE_INVALID
	for _, tc := range []struct {
		name        string
		httpStatus  int
		proxyJSON   string
		wireCode    connect.Code
		wantCode    connect.Code
		wantMessage string
		wantState   sandrunv1.OwnSandLinkState
	}{
		{"devices", 0, "", 0, 0, "", active},
		{"proxy 401", http.StatusUnauthorized, "", 0, connect.CodeUnavailable, unavailable, active},
		{"proxy 403", http.StatusForbidden, "", 0, connect.CodeInternal, "internal error", active},
		{"proxy JSON 403", http.StatusForbidden, `{"message":"proxy access denied"}`, 0, connect.CodeInternal, "internal error", active},
		{"proxy 404", http.StatusNotFound, "", 0, connect.CodeInternal, "internal error", active},
		{"wire unauthenticated", 0, "", connect.CodeUnauthenticated, connect.CodeFailedPrecondition, capacityKeyRejected, invalid},
		{"wire permission denied", 0, "", connect.CodePermissionDenied, connect.CodeFailedPrecondition, capacityKeyRejected, active},
		{"wire resource exhausted", 0, "", connect.CodeResourceExhausted, connect.CodeResourceExhausted, "OwnSand: " + diagnostic + " [REDACTED]", active},
		{"wire not found", 0, "", connect.CodeNotFound, connect.CodeInternal, "internal error", active},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var injectError atomic.Bool
			const procedure = ownsandv1connect.DeviceServiceListDevicesProcedure
			rpc := connect.NewUnaryHandler(procedure,
				func(context.Context, *connect.Request[ownsandv1.ListDevicesRequest]) (*connect.Response[ownsandv1.ListDevicesResponse], error) {
					if injectError.Load() && tc.wireCode != 0 {
						return nil, connect.NewError(tc.wireCode, errors.New(diagnostic+" "+key))
					}
					return connect.NewResponse(&ownsandv1.ListDevicesResponse{Devices: []*ownsandv1.Device{{DeviceId: deviceID}}}), nil
				})
			mux := http.NewServeMux()
			mux.HandleFunc(procedure, func(w http.ResponseWriter, r *http.Request) {
				if injectError.Load() && tc.httpStatus != 0 {
					if tc.proxyJSON != "" {
						w.Header().Set("Content-Type", "application/json")
						w.WriteHeader(tc.httpStatus)
						_, _ = w.Write([]byte(tc.proxyJSON))
						return
					}
					http.Error(w, diagnostic, tc.httpStatus)
					return
				}
				rpc.ServeHTTP(w, r)
			})
			server := httptest.NewUnstartedServer(mux)
			server.Config.Protocols = new(http.Protocols)
			server.Config.Protocols.SetUnencryptedHTTP2(true)
			server.Start()
			t.Cleanup(server.Close)

			factory := ownsandclient.SDKFactory{BaseURL: server.URL}
			w := newWorkWorldWithProvider(t, devsession.Timing{}, ownsandfake.New(), factory)
			w.env.StopBackground()
			injectError.Store(true)
			resp, err := w.env.User(w.org.Member).Work.GetCapacity(t.Context(), connect.NewRequest(&sandrunv1.GetCapacityRequest{
				OrganizationId: w.org.ID,
			}))
			if tc.wantCode == 0 {
				if err != nil {
					t.Fatal(err)
				}
				if devices := resp.Msg.GetDevices(); len(devices) != 1 || devices[0].GetOwnsandDeviceId() != deviceID {
					t.Fatalf("GetCapacity returned %v, want device %q", devices, deviceID)
				}
			} else {
				assertCapacityError(t, err, tc.wantCode, tc.wantMessage)
			}
			assertCapacityLinkState(t, w, tc.wantState)
			if tc.httpStatus == http.StatusForbidden && tc.proxyJSON != "" {
				client, err := factory.New(w.osOrg, key)
				if err != nil {
					t.Fatal(err)
				}
				_, err = client.ListDevices(t.Context())
				if connect.CodeOf(err) != connect.CodePermissionDenied || !connect.IsWireError(err) {
					t.Fatalf("ListDevices outside GetCapacity returned %v, want wire permission_denied", err)
				}
			}
			logs := w.env.Logs.String()
			if strings.Contains(logs, key) {
				t.Fatal("capacity logs contain the OwnSand API key")
			}
			if tc.wireCode == connect.CodeNotFound && !strings.Contains(logs, "OwnSand answered not_found: "+diagnostic+" [REDACTED]") {
				t.Fatal("capacity logs lack the redacted OwnSand diagnostic")
			}
		})
	}
}

func assertCapacityError(t *testing.T, err error, code connect.Code, message string) {
	t.Helper()
	wantCode(t, "get capacity", err, code)
	var connectErr *connect.Error
	if !errors.As(err, &connectErr) || connectErr.Message() != message {
		t.Fatalf("capacity error = %v, want message %q", err, message)
	}
}

func assertCapacityLinkState(t *testing.T, w *workWorld, state sandrunv1.OwnSandLinkState) {
	t.Helper()
	resp, err := w.env.User(w.org.Member).OwnSandLink.GetOwnSandLink(t.Context(), connect.NewRequest(&sandrunv1.GetOwnSandLinkRequest{
		OrganizationId: w.org.ID,
	}))
	if err != nil {
		t.Fatal(err)
	}
	if got := resp.Msg.GetLink().GetState(); got != state {
		t.Fatalf("link state = %v, want %v", got, state)
	}
}
