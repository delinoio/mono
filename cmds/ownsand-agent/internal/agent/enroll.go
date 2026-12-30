// SPDX-License-Identifier: FSL-1.1-ALv2

package agent

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"time"

	"connectrpc.com/connect"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/cpclient"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/identity"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/store"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/sysinfo"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/version"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// ErrAlreadyEnrolled reports a state directory with a device identity.
var ErrAlreadyEnrolled = errors.New("agent: this device is already enrolled; run `ownsand-agent reset` first")

// ErrPendingOrganization keeps retries bound to the original request.
var ErrPendingOrganization = errors.New("agent: enrollment in another organization is pending")

// ErrEnrollTimeout reports that the control plane did not answer the Enroll
// call within the enrollment deadline. It also matches
// context.DeadlineExceeded.
var ErrEnrollTimeout = errors.New("enrollment timed out")

// enrollLockWait bounds how long Enroll waits for another enrollment of the
// same state directory. It exceeds the default Enroll call deadline (30
// seconds), so a waiting command outlasts a holder that stalls until its
// deadline and then sees its pending key or its completed identity.
const enrollLockWait = 45 * time.Second

// Enroll creates the device key pair and enrolls the device with a
// one-time enrollment token. The key is written before the call, so a retry
// after a lost response uses the same key, which the control plane accepts
// with the same token until the token expires. The token is never written
// or logged. On Linux the key and its directory entries are flushed to
// stable storage before the call. A retry flushes the directory entries
// again, and a flush failure ends enrollment before the call. After the call,
// the saved origin and then the completed identity are each flushed to stable
// storage before success is reported, and a flush failure is returned as an
// enrollment error. The Enroll call
// has the deadline cp.EnrollTimeout (30 seconds by default): a control plane
// that accepts the call and never answers ends it with ErrEnrollTimeout, and
// the pending key stays for a retry. An earlier deadline or cancellation of
// ctx ends the call at once, with its own error. A reply or an RPC error that
// returns after ctx ended also ends with ctx's error, and an RPC error stays
// identifiable in it.
//
// The whole sequence (the identity read, the pending key write or flush,
// the Enroll call and the completion write) runs under the state directory's
// enrollment lock, so two commands never use different pending keys for one
// attempt and a later command cannot replace the key or the completed
// identity of an earlier one. A command that finds the lock held waits up to
// 45 seconds, reads the identity the holder left (a pending key that it then
// reuses, or the completed identity, which ends it with ErrAlreadyEnrolled)
// and otherwise fails with store.ErrEnrollmentBusy. Other state directories
// are independent.
func Enroll(ctx context.Context, st *store.Store, cp *cpclient.Client, token, name string, logger *slog.Logger) (*store.Identity, error) {
	return EnrollForOrganization(ctx, st, cp, token, name, "", logger)
}

// EnrollForOrganization binds desktop enrollment to the selected organization.
// Token-based CLI enrollment can also resume a pending organization.
func EnrollForOrganization(ctx context.Context, st *store.Store, cp *cpclient.Client, token, name, expected string, logger *slog.Logger) (*store.Identity, error) {
	return enroll(ctx, st, cp, token, name, expected, nil, logger)
}

func enroll(ctx context.Context, st *store.Store, cp *cpclient.Client, token, name, expected string, browser io.Writer, logger *slog.Logger) (*store.Identity, error) {
	lctx, lcancel := context.WithTimeout(ctx, enrollLockWait)
	unlock, err := st.LockEnrollment(lctx)
	lcancel()
	if err != nil {
		logger.Error("enrollment lock not acquired", "error", err)
		return nil, fmt.Errorf("agent: enroll: %w", err)
	}
	defer unlock()

	// A confirmed removal that was not finished still owns the directory: its
	// final deletion could otherwise remove the identity written below. Finish
	// it first. The lock is held, so the record is checked under the lock.
	if finished, err := st.FinishConfirmedRemovalLocked(); err != nil {
		logger.Error("finish confirmed device removal failed", "error", err)
		return nil, fmt.Errorf("agent: enroll: a confirmed device removal is not finished: %w", err)
	} else if finished {
		logger.Info("finished a confirmed device removal before enrollment")
		// The finished removal deleted the state layout. Restore it before the
		// new identity is written, as for a first enrollment, so that status
		// reports empty inventories before the service starts.
		if err := st.RestoreLayoutLocked(); err != nil {
			logger.Error("restore the state layout after a confirmed device removal failed", "error", err)
			return nil, fmt.Errorf("agent: enroll: restore the state layout: %w", err)
		}
	}

	// The completion write at the end of enrollment reads agent.json. An
	// existing record that cannot be read would fail it after the control
	// plane spent the one-time token, so report it before any key write or
	// call. An absent record is the first-enrollment path.
	if _, err := st.LoadAgent(); err != nil && !errors.Is(err, store.ErrNotFound) {
		logger.Error("saved agent state is unreadable", "file", store.AgentFile, "error", err)
		return nil, fmt.Errorf("agent: enroll: read %s: %w", store.AgentFile, err)
	}

	id, err := st.LoadIdentity()
	switch {
	case err == nil && id.DeviceID != "":
		return nil, ErrAlreadyEnrolled
	case err == nil:
		if id.PendingOrganizationID != "" {
			if expected != "" && !strings.EqualFold(expected, id.PendingOrganizationID) {
				return nil, ErrPendingOrganization
			}
			expected = id.PendingOrganizationID
		} else if expected != "" {
			id.PendingOrganizationID = strings.ToLower(expected)
			if err := st.SaveIdentityDurable(id); err != nil {
				return nil, err
			}
		}
		if err := st.SyncPendingIdentityDirectories(); err != nil {
			return nil, err
		}
	case errors.Is(err, store.ErrNotFound):
		_, seed, gerr := identity.Generate()
		if gerr != nil {
			return nil, gerr
		}
		id = &store.Identity{PrivateKeySeed: seed, PendingOrganizationID: strings.ToLower(expected)}
		// The key must be durable, directory entry included, before the
		// call spends the one-time token. A failure ends the enrollment
		// here, with the token unused.
		if err := st.SaveIdentityDurable(id); err != nil {
			return nil, err
		}
	default:
		return nil, err
	}
	key, err := identity.FromSeed(id.PrivateKeySeed)
	if err != nil {
		return nil, err
	}
	if browser != nil {
		token, expected, err = browserApproval(ctx, cp, key.PublicKey(), name, expected, browser)
		if err != nil {
			return nil, err
		}
		// Bind recovery to the approved organization before spending the token.
		id.PendingOrganizationID = expected
		if err := st.SaveIdentityDurable(id); err != nil {
			return nil, err
		}
	}
	rctx, cancel := cp.EnrollContext(ctx)
	defer cancel()
	resp, err := cp.Agent.Enroll(rctx, connect.NewRequest(&ownsandv1.EnrollRequest{
		EnrollmentToken:        token,
		ExpectedOrganizationId: expected,
		PublicKey:              key.PublicKey(),
		Name:                   name,
		HostOs:                 sysinfo.HostOS(),
		Arch:                   sysinfo.Arch(),
		AgentVersion:           version.Version,
	}))
	if err != nil {
		if enrollDeadlineEnded(ctx, rctx, err) {
			logger.Error("enrollment timed out", "timeout", cp.EnrollTimeout().String())
			return nil, fmt.Errorf("agent: enroll: no answer within %s: %w: %w", cp.EnrollTimeout(), ErrEnrollTimeout, context.DeadlineExceeded)
		}
		// An RPC error can return after the caller's context ended and carry
		// no context error: the client can already hold the response when
		// the context ends, and the server can answer the caller's own
		// deadline before the client timer fires. Report the caller's error
		// with the RPC error.
		cerr := callerEndError(ctx, rctx)
		if cerr == nil && connect.CodeOf(err) == connect.CodeDeadlineExceeded && callerDeadlineFirst(ctx, rctx) {
			cerr = context.DeadlineExceeded
		}
		if cerr != nil && !errors.Is(err, cerr) {
			err = fmt.Errorf("%w: %w", err, cerr)
		}
		logger.Error("enrollment failed", "code", connect.CodeOf(err).String(), "caller_error", cerr)
		return nil, fmt.Errorf("agent: enroll: %w", err)
	}
	// A reply that arrives after the caller's cancellation or the enrollment
	// deadline is late: the caller already gave up or the call already timed
	// out, so complete nothing. The pending key stays and a retry enrolls
	// with it, as for a transport error. The client can return a nominal
	// reply even after its context ended, because the response may already
	// be in flight when the context ends. A reply that arrives at or after
	// the deadline also counts as late when the deadline timer has not yet
	// published the context's error (enrollDeadlineElapsed).
	if ctx.Err() != nil {
		logger.Error("enrollment reply arrived after the caller's context ended", "error", ctx.Err())
		return nil, fmt.Errorf("agent: enroll: %w", ctx.Err())
	}
	if enrollDeadlineElapsed(rctx) {
		if callerDeadlineFirst(ctx, rctx) {
			// The caller's own deadline ended the call; its timer can fire
			// just before ctx reports it. Report it as the caller's error.
			logger.Error("enrollment reply arrived after the caller's deadline")
			return nil, fmt.Errorf("agent: enroll: %w", context.DeadlineExceeded)
		}
		logger.Error("enrollment reply arrived after the enrollment deadline", "timeout", cp.EnrollTimeout().String())
		return nil, fmt.Errorf("agent: enroll: no answer within %s: %w: %w", cp.EnrollTimeout(), ErrEnrollTimeout, context.DeadlineExceeded)
	}
	deviceID := resp.Msg.GetDeviceId()
	if deviceID == "" {
		logger.Error("enrollment response missing device ID")
		return nil, errors.New("agent: enroll: control plane response is missing device ID")
	}
	// An identity without an organization ID would be saved as enrolled and
	// ends every later command with an unusable identity. Treat the reply as
	// incomplete like a missing device ID: nothing is written, the pending
	// key stays and a retry with a complete reply enrolls.
	organizationID := resp.Msg.GetOrganizationId()
	if organizationID == "" {
		logger.Error("enrollment response missing organization ID")
		return nil, errors.New("agent: enroll: control plane response is missing organization ID")
	}
	if expected != "" && !strings.EqualFold(organizationID, expected) {
		return nil, errors.New("agent: unexpected enrollment organization")
	}
	// The identity with a device ID is the "enrolled" marker, so persist the
	// origin that run needs first. A failure at either write leaves the
	// pending-key identity, and a retry enrolls again with the same key. On
	// Linux each rename is flushed to its directory before the next step, so
	// the origin is durable before the marker and the marker is durable
	// before this function reports success. A failed flush is an enrollment
	// error. After a failed second flush the completed identity file is
	// already in place, so a retry reports ErrAlreadyEnrolled.
	if _, err := st.UpdateAgent(func(a *store.AgentState) error {
		a.APIURL = cp.APIURL
		a.Removal = store.RemovalRecord{}
		return nil
	}); err != nil {
		return nil, err
	}
	if err := st.SyncStateDirectory(); err != nil {
		logger.Error("enrollment origin is not durable", "file", store.AgentFile, "error", err)
		return nil, fmt.Errorf("agent: enroll: flush %s: %w", store.AgentFile, err)
	}
	id.PendingOrganizationID = ""
	id.DeviceID = deviceID
	id.OrganizationID = organizationID
	if err := st.SaveIdentity(id); err != nil {
		return nil, err
	}
	if err := st.SyncStateDirectory(); err != nil {
		logger.Error("enrollment identity is not durable", "file", store.IdentityFile, "error", err)
		return nil, fmt.Errorf("agent: enroll: flush %s: %w", store.IdentityFile, err)
	}
	logger.Info("enrolled", "device_id", id.DeviceID, "organization_id", id.OrganizationID)
	return id, nil
}

// enrollDeadlineElapsed reports whether the Enroll call's context has ended
// or its deadline has been reached. The context publishes its deadline error
// from a timer, so a reply processed at or after the deadline can still see
// a nil Err; the clock decides then. The deadline is the earlier of the
// caller's and the enrollment deadline, so this also covers a caller
// deadline whose timer has not fired.
func enrollDeadlineElapsed(rctx context.Context) bool {
	if rctx.Err() != nil {
		return true
	}
	deadline, ok := rctx.Deadline()
	return ok && !time.Now().Before(deadline)
}

// callerDeadlineFirst reports whether the caller's context ends the call no
// later than the enrollment deadline. rctx derives from ctx, so its deadline
// is the earlier of the two and equals the caller's when the caller's is
// earlier or equal.
func callerDeadlineFirst(ctx, rctx context.Context) bool {
	callerDeadline, ok := ctx.Deadline()
	if !ok {
		return false
	}
	enrollDeadline, _ := rctx.Deadline()
	return !callerDeadline.After(enrollDeadline)
}

// callerEndError returns the error of a caller context that has ended, and
// nil while it is active. A caller deadline that has been reached counts as
// ended before its timer publishes the error (see enrollDeadlineElapsed).
func callerEndError(ctx, rctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if callerDeadlineFirst(ctx, rctx) && enrollDeadlineElapsed(rctx) {
		return context.DeadlineExceeded
	}
	return nil
}

// enrollDeadlineEnded reports whether the enrollment deadline, and not the
// caller's context, ended the Enroll call with err. The server sees the
// deadline through the Connect timeout header and can answer
// deadline_exceeded just before the client timer fires, so that code counts
// as a deadline too. It does not say whose deadline it was, and the caller's
// context can still look live at that moment. Comparing the two deadlines
// does not depend on which timer fires first: a caller deadline that is
// earlier than or equal to the enrollment deadline is the caller's.
func enrollDeadlineEnded(ctx, rctx context.Context, err error) bool {
	if ctx.Err() != nil || callerDeadlineFirst(ctx, rctx) {
		return false
	}
	return errors.Is(rctx.Err(), context.DeadlineExceeded) || connect.CodeOf(err) == connect.CodeDeadlineExceeded
}
