// SPDX-License-Identifier: FSL-1.1-ALv2

// Package membership answers from SandRun who belongs to an organization, and
// removes the data of users who left.
package membership

import (
	"context"
	"errors"
	"sync"
	"time"

	"connectrpc.com/connect"
	"golang.org/x/sync/singleflight"

	pb "github.com/delinoio/mono/protos/delino/sandcrew/v1"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/sandrun"
)

const (
	// TTL is the longest time that an answer of SandRun is used.
	TTL = 30 * time.Second
	// lookupDeadline bounds one read, so that an open stream ends soon when
	// SandRun does not answer.
	lookupDeadline = 10 * time.Second
	maxEntries     = 100_000
)

var (
	// ErrNotMember is the answer for every organization that the user does not
	// belong to, whether it exists or not.
	ErrNotMember = connect.NewError(connect.CodeNotFound, errors.New("organization not found"))
	// ErrUnavailable is the answer when SandRun did not confirm the membership.
	ErrUnavailable = connect.NewError(connect.CodeUnavailable, errors.New("The membership cannot be checked right now. Try again in a moment."))
	errRole        = connect.NewError(connect.CodePermissionDenied, errors.New("Only an owner or admin of the organization can do this."))
)

type key struct{ user, org string }
type entry struct {
	role    pb.Role // unspecified when the user is not a member
	expires time.Time
}

// Cache holds memberships and their absence for at most TTL.
type Cache struct {
	api      sandrun.API
	ttl      time.Duration
	deadline time.Duration
	now      func() time.Time
	flight   singleflight.Group
	mu       sync.Mutex
	entries  map[key]entry
}

// Options replace the constants of the contract in tests.
type Options struct {
	TTL, Deadline time.Duration
	Now           func() time.Time
}

func NewCache(api sandrun.API, o Options) *Cache {
	c := &Cache{api: api, ttl: TTL, deadline: lookupDeadline, now: time.Now, entries: map[key]entry{}}
	if o.TTL > 0 {
		c.ttl = o.TTL
	}
	if o.Deadline > 0 {
		c.deadline = o.Deadline
	}
	if o.Now != nil {
		c.now = o.Now
	}
	return c
}

// Check returns the role of the user in the organization and the time until
// which it is valid. It reads SandRun when no fresh entry exists and never
// answers from an expired one. ErrNotMember and ErrUnavailable are the only
// errors besides the end of ctx.
func (c *Cache) Check(ctx context.Context, user, org string) (pb.Role, time.Time, error) {
	k := key{user, org}
	c.mu.Lock()
	e, ok := c.entries[k]
	c.mu.Unlock()
	if !ok || !c.now().Before(e.expires) {
		var err error
		if e, err = c.fetch(ctx, k); err != nil {
			return 0, time.Time{}, err
		}
	}
	if e.role == pb.Role_ROLE_UNSPECIFIED {
		return 0, e.expires, ErrNotMember
	}
	return e.role, e.expires, nil
}

// Now returns the clock of the expiry times.
func (c *Cache) Now() time.Time { return c.now() }

// fetch lets each waiter leave without ending the shared read.
func (c *Cache) fetch(ctx context.Context, k key) (entry, error) {
	result := c.flight.DoChan(k.user+"\x00"+k.org, func() (any, error) {
		read, cancel := context.WithTimeout(context.WithoutCancel(ctx), c.deadline)
		defer cancel()
		// The answer is as old as the start of the read.
		start := c.now()
		role, err := readSandRunRole(read, c.api, k.user, k.org)
		if err != nil && err != ErrNotMember {
			return entry{}, err
		}
		e := entry{role: role, expires: start.Add(c.ttl)}
		c.put(k, e)
		return e, nil
	})
	select {
	case <-ctx.Done():
		return entry{}, ctx.Err()
	case r := <-result:
		if r.Err != nil {
			return entry{}, r.Err
		}
		return r.Val.(entry), nil
	}
}

// CheckCurrentSandRun reads membership without the cache or its in-flight reads.
func CheckCurrentSandRun(ctx context.Context, api sandrun.API, user, org string) error {
	read, cancel := context.WithTimeout(ctx, lookupDeadline)
	defer cancel()
	_, err := readSandRunRole(read, api, user, org)
	return err
}

func readSandRunRole(ctx context.Context, api sandrun.API, user, org string) (pb.Role, error) {
	membership, err := api.GetOrganization(ctx, user, org)
	if sandrun.Code(err) == connect.CodeNotFound {
		return 0, ErrNotMember
	}
	// The role numbers of both schemas are equal copies.
	role := pb.Role(membership.GetCallerRole())
	if err != nil || role < pb.Role_ROLE_OWNER || role > pb.Role_ROLE_MEMBER {
		return 0, ErrUnavailable
	}
	return role, nil
}

func (c *Cache) put(k key, e entry) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.entries) >= maxEntries {
		now := c.now()
		for old, v := range c.entries {
			if !now.Before(v.expires) {
				delete(c.entries, old)
			}
		}
		if len(c.entries) >= maxEntries {
			clear(c.entries)
		}
	}
	c.entries[k] = e
}

// Access is the role that an action needs.
type Access uint8

const (
	// Member permits every role.
	Member Access = iota
	// Manager permits owner and admin.
	Manager
)

// Require checks that the user belongs to the organization with the access.
func (c *Cache) Require(ctx context.Context, user, org string, access Access) (pb.Role, error) {
	role, _, err := c.Check(ctx, user, org)
	if err != nil {
		return 0, err
	}
	if access == Manager && role != pb.Role_ROLE_OWNER && role != pb.Role_ROLE_ADMIN {
		return 0, errRole
	}
	return role, nil
}
