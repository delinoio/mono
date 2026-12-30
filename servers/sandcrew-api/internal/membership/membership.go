// SPDX-License-Identifier: FSL-1.1-ALv2

// Package membership binds private resources to current Accounts memberships.
package membership

import (
	"errors"
	"time"

	"connectrpc.com/connect"
)

// TTL bounds the lifetime of a grant on an open stream or active session.
const TTL = 30 * time.Second

var (
	// ErrNotMember is the answer for every organization that the user does not
	// belong to, whether it exists or not.
	ErrNotMember = connect.NewError(connect.CodeNotFound, errors.New("organization not found"))
	// ErrUnavailable is the answer when Accounts did not confirm the membership.
	ErrUnavailable = connect.NewError(connect.CodeUnavailable, errors.New("The membership cannot be checked right now. Try again in a moment."))
	errRole        = connect.NewError(connect.CodePermissionDenied, errors.New("Only an owner or admin of the organization can do this."))
)

// Access is the role that an action needs.
type Access uint8

const (
	// Member permits every role.
	Member Access = iota
	// Manager permits owner and admin.
	Manager
)
