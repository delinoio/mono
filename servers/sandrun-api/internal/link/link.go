// SPDX-License-Identifier: FSL-1.1-ALv2

// Package link implements OwnSandLinkService and gives the other layers the
// OwnSand client of an organization. The owning contract is the OwnSand link
// section of docs/servers-sandrun-api-foundation.md.
//
// The OwnSand API key is stored encrypted (package secrets) with the
// associated data AssociatedData("ownsand_link", <organization ID>). A call
// that OwnSand rejects with unauthenticated marks the link INVALID, which
// stops dispatch for the organization until an admin sets a new key.
package link

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"
	"google.golang.org/protobuf/proto"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/protos/delino/sandrun/v1/sandrunv1connect"
	"github.com/delinoio/mono/servers/sandrun-api/internal/api"
	"github.com/delinoio/mono/servers/sandrun-api/internal/app"
	"github.com/delinoio/mono/servers/sandrun-api/internal/authz"
	"github.com/delinoio/mono/servers/sandrun-api/internal/db"
	"github.com/delinoio/mono/servers/sandrun-api/internal/jobs"
	"github.com/delinoio/mono/servers/sandrun-api/internal/metrics"
	"github.com/delinoio/mono/servers/sandrun-api/internal/ownsandclient"
	"github.com/delinoio/mono/servers/sandrun-api/internal/secrets"
)

// ownsandAPIKeyPrefix is the prefix of OwnSand organization API keys.
const ownsandAPIKeyPrefix = "osk_"

// maxAPIKeyLength bounds the stored key; an OwnSand key has 47 characters.
const maxAPIKeyLength = 256

// Link is a stored OwnSand link without the key.
type Link struct {
	LinkID                string
	OrganizationID        string
	OwnSandOrganizationID string
	State                 sandrunv1.OwnSandLinkState
	Removing              bool
	CredentialSetTime     time.Time
	CredentialRevision    string
	CreateTime            time.Time
}

// Dispatchable reports whether the dispatcher may create runners for the
// organization: the link is ACTIVE and no removal is in progress.
func (l Link) Dispatchable() bool {
	return l.State == sandrunv1.OwnSandLinkState_OWN_SAND_LINK_STATE_ACTIVE && !l.Removing
}

func (l Link) proto() *sandrunv1.OwnSandLink {
	return &sandrunv1.OwnSandLink{
		OwnsandLinkId: l.LinkID, OrganizationId: l.OrganizationID, OwnsandOrganizationId: l.OwnSandOrganizationID, State: l.State,
		CredentialSet: true, CredentialSetAt: api.Timestamp(l.CredentialSetTime), CreateTime: api.Timestamp(l.CreateTime),
	}
}

// RemovalHook lets a later layer clean up when RemoveOwnSandLink runs. When
// the hooks run, the link is marked as being removed, so the dispatcher
// creates no new runner. Prepare runs outside a transaction and may call
// OwnSand with Links.ClientForRemoval (for example, to delete the runners'
// sandboxes); an error stops the removal and keeps the link. InTx runs in
// the transaction that deletes the link, after the organization row lock.
// Its optional callback runs only if that transaction commits.
type RemovalHook struct {
	Name    string
	Prepare func(ctx context.Context, orgID string) error
	InTx    func(ctx context.Context, tx pgx.Tx, orgID string) (afterCommit func(context.Context), err error)
}

// Links reads links and builds the OwnSand clients of organizations.
type Links struct {
	svc     *api.Service
	factory ownsandclient.Factory
	metrics *metrics.Metrics
	removal RemovalOptions
	hooks   []RemovalHook

	mu      sync.Mutex
	clients map[string]cachedClient
	lookups map[string]*clientLookups
}

type cachedClient struct {
	revision string
	client   ownsandclient.Client
}

type clientLookups struct {
	active int
}

// Register mounts OwnSandLinkService and its daily re-encryption job and
// returns the Links of the other layers.
func Register(r *app.Registry, factory ownsandclient.Factory, m *metrics.Metrics, removal RemovalOptions) *Links {
	if removal.LeaseDuration <= 0 {
		removal.LeaseDuration = time.Minute
	}
	l := &Links{
		svc: r.Service, factory: factory, metrics: m, removal: removal,
		clients: make(map[string]cachedClient),
		lookups: make(map[string]*clientLookups),
	}
	r.Handle(sandrunv1connect.NewOwnSandLinkServiceHandler(&Handler{links: l}, r.HandlerOptions()...))
	r.OnOrganizationDeletion(api.OrganizationDeletionHook{
		Name: "ownsand_link",
		Prepare: func(_ context.Context, d api.OrganizationDeletion) (api.OrganizationDeletionSteps, error) {
			return api.OrganizationDeletionSteps{
				AfterCommit: func(context.Context) { l.forget(d.OrganizationID) },
				Unconfirmed: func(ctx context.Context) { l.reconcileUncertainRemoval(ctx, d.OrganizationID) },
			}, nil
		},
	})
	r.AddDailyJob(jobs.Job{Name: "reencrypt_ownsand_links", Run: func(ctx context.Context, _ time.Time) (int64, error) { return l.Reencrypt(ctx, l.svc.Secrets) }})
	return l
}

// OnRemoval registers a removal hook. Hooks run in registration order.
func (l *Links) OnRemoval(h RemovalHook) { l.hooks = append(l.hooks, h) }

// Get returns the link of an organization; ok is false without a link.
func (l *Links) Get(ctx context.Context, q db.Querier, orgID string) (Link, bool, error) {
	var lk Link
	var state int16
	err := q.QueryRow(ctx, `SELECT ownsand_link_id::text, organization_id::text, ownsand_organization_id::text, state, removing, credential_set_time, create_time, credential_revision::text
		FROM ownsand_links WHERE organization_id = $1`, orgID).Scan(&lk.LinkID, &lk.OrganizationID, &lk.OwnSandOrganizationID, &state, &lk.Removing, &lk.CredentialSetTime, &lk.CreateTime, &lk.CredentialRevision)
	if errors.Is(err, pgx.ErrNoRows) {
		return Link{}, false, nil
	}
	if err != nil {
		return Link{}, false, err
	}
	lk.State = sandrunv1.OwnSandLinkState(state)
	return lk, true, nil
}

// LockDispatchable checks that the specified link can still dispatch and holds a
// share lock until the transaction ends. Call it after locking the organization
// and before locking the profile. Unlink must wait for this lock before marking
// the link for removal.
func (l *Links) LockDispatchable(ctx context.Context, tx pgx.Tx, orgID, linkID string) (bool, error) {
	var row int
	err := tx.QueryRow(ctx, `SELECT 1 FROM ownsand_links
		WHERE organization_id = $1 AND ownsand_link_id = $2 AND state = $3 AND NOT removing FOR SHARE`,
		orgID, linkID, int16(sandrunv1.OwnSandLinkState_OWN_SAND_LINK_STATE_ACTIVE)).Scan(&row)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

func associatedData(orgID string) []byte { return secrets.AssociatedData("ownsand_link", orgID) }

// Client returns the OwnSand client of an organization with an ACTIVE link.
// Without a link, or with an INVALID one, it fails with failed_precondition.
func (l *Links) Client(ctx context.Context, orgID string) (ownsandclient.Client, Link, error) {
	return l.client(ctx, orgID, false)
}

// ClientForRemoval returns the client also while the link is being removed
// or INVALID, for clean-up calls (they fail with unauthenticated when the key
// is no longer valid).
func (l *Links) ClientForRemoval(ctx context.Context, orgID string) (ownsandclient.Client, Link, error) {
	return l.client(ctx, orgID, true)
}

func (l *Links) client(ctx context.Context, orgID string, any bool) (ownsandclient.Client, Link, error) {
	// Register before reading the link so eviction can invalidate a lookup
	// whose read overlaps the commit.
	lookups := l.beginLookup(orgID)
	var built cachedClient
	defer func() { l.finishLookup(orgID, lookups, built) }()
	// Remember the cached client before the read. A missing row evicts only
	// this entry, so a newer link's client that a concurrent lookup cached
	// meanwhile stays.
	observed, hadObserved := l.cachedEntry(orgID)

	s := l.svc
	var lk Link
	var state int16
	var keyID string
	var ciphertext []byte
	err := s.DB.Pool.QueryRow(ctx, `SELECT ownsand_organization_id::text, state, removing, credential_set_time, create_time, credential_revision::text, api_key_key_id, api_key_ciphertext
		FROM ownsand_links WHERE organization_id = $1`, orgID).Scan(&lk.OwnSandOrganizationID, &state, &lk.Removing, &lk.CredentialSetTime, &lk.CreateTime, &lk.CredentialRevision, &keyID, &ciphertext)
	if errors.Is(err, pgx.ErrNoRows) {
		// The link is gone. A commit whose reply was lost can leave its
		// client cached, because the post-commit eviction never ran.
		l.evictObserved(orgID, observed, hadObserved)
		return nil, Link{}, api.ErrPrecondition("the organization has no OwnSand link")
	}
	if err != nil {
		return nil, Link{}, err
	}
	lk.OrganizationID = orgID
	lk.State = sandrunv1.OwnSandLinkState(state)
	if !any && lk.State != sandrunv1.OwnSandLinkState_OWN_SAND_LINK_STATE_ACTIVE {
		return nil, lk, api.ErrPrecondition("the OwnSand link is invalid; an admin must set a new OwnSand API key")
	}
	l.mu.Lock()
	cached, ok := l.clients[orgID]
	l.mu.Unlock()
	if ok && cached.revision == lk.CredentialRevision {
		return cached.client, lk, nil
	}
	key, err := s.Secrets.Open(secrets.Sealed{KeyID: keyID, Ciphertext: ciphertext}, associatedData(orgID))
	if err != nil {
		return nil, lk, fmt.Errorf("decrypt the OwnSand API key: %w", err)
	}
	inner, err := l.factory.New(lk.OwnSandOrganizationID, string(key))
	clear(key)
	if err != nil {
		return nil, lk, err
	}
	revision := lk.CredentialRevision
	c := l.instrument(orgID, inner, func() { l.markInvalid(orgID, revision) })
	built = cachedClient{revision: revision, client: c}
	return c, lk, nil
}

// CredentialSuperseded reports whether the link of an organization now holds
// another credential revision than revision, which a client from Client or
// ClientForRemoval carried: an admin replaced the key, or removed the link and
// linked again. A missing link is not superseded; it has no key to use.
func (l *Links) CredentialSuperseded(ctx context.Context, orgID, revision string) (bool, error) {
	var current string
	err := l.svc.DB.Pool.QueryRow(ctx, "SELECT credential_revision::text FROM ownsand_links WHERE organization_id = $1", orgID).Scan(&current)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return current != revision, nil
}

func (l *Links) beginLookup(orgID string) *clientLookups {
	l.mu.Lock()
	defer l.mu.Unlock()
	lookups := l.lookups[orgID]
	if lookups == nil {
		lookups = &clientLookups{}
		l.lookups[orgID] = lookups
	}
	lookups.active++
	return lookups
}

func (l *Links) finishLookup(orgID string, lookups *clientLookups, built cachedClient) {
	l.mu.Lock()
	defer l.mu.Unlock()
	// Eviction detaches the old group of lookups. Only lookups in the
	// current group may publish a client or update its count.
	if l.lookups[orgID] != lookups {
		return
	}
	if built.client != nil {
		l.clients[orgID] = built
	}
	lookups.active--
	if lookups.active == 0 {
		delete(l.lookups, orgID)
	}
}

func (l *Links) instrument(orgID string, inner ownsandclient.Client, onUnauthenticated func()) ownsandclient.Client {
	return &ownsandclient.Instrumented{Inner: inner, Metrics: l.metrics, Logger: l.svc.Logger, OrganizationID: orgID, OnUnauthenticated: onUnauthenticated}
}

// markInvalid marks the link INVALID when the key that failed is still the
// stored key, so a key that an admin set meanwhile stays ACTIVE.
func (l *Links) markInvalid(orgID, revision string) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	tag, err := l.svc.DB.Pool.Exec(ctx, `UPDATE ownsand_links SET state = $3 WHERE organization_id = $1 AND credential_revision = $2 AND state = $4`,
		orgID, revision, int16(sandrunv1.OwnSandLinkState_OWN_SAND_LINK_STATE_INVALID), int16(sandrunv1.OwnSandLinkState_OWN_SAND_LINK_STATE_ACTIVE))
	if err != nil {
		l.svc.Logger.Warn("ownsand_link_invalidate_failed", slog.String("organization_id", orgID), slog.Any("error", err))
		return
	}
	if tag.RowsAffected() > 0 {
		l.svc.Logger.Warn("ownsand_link_invalid", slog.String("organization_id", orgID),
			slog.String("detail", "OwnSand rejected the API key; dispatch stops until an admin sets a new key"))
	}
}

func (l *Links) forget(orgID string) {
	l.mu.Lock()
	delete(l.clients, orgID)
	delete(l.lookups, orgID)
	l.mu.Unlock()
}

// forgetAfterKeyWrite evicts the client of the previous key once tx, which
// writes a new key, has committed, including a commit that PostgreSQL confirms
// after its reply was lost. It also evicts when that outcome stays unknown,
// because the new key can still be durable. A rollback or a rejected commit
// keeps the client.
func (l *Links) forgetAfterKeyWrite(tx pgx.Tx, orgID string) {
	db.AfterCommit(tx, func() { l.forget(orgID) })
	db.OnCommitSettled(tx, func(outcome db.CommitOutcome) {
		if outcome == db.CommitOutcomeUnknown {
			l.forget(orgID)
			l.svc.Logger.Warn("ownsand_link_set_commit_outcome_unknown", slog.String("organization_id", orgID))
		}
	})
}

func (l *Links) cachedEntry(orgID string) (cachedClient, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	c, ok := l.clients[orgID]
	return c, ok
}

// evictObserved drops the cached client that a caller saw before it found the
// link row missing. It keeps a client with another credential revision,
// because a newer link or key replaced it. It also detaches the lookups in
// flight, so a lookup that read the removed row cannot publish its client.
func (l *Links) evictObserved(orgID string, observed cachedClient, hadObserved bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if cur, ok := l.clients[orgID]; ok && hadObserved && cur.revision == observed.revision {
		delete(l.clients, orgID)
	}
	delete(l.lookups, orgID)
}

// uncertainRemovalTimeout bounds the reconciliation after a failed removal
// transaction, including its wait for a pending delete of the link row.
const uncertainRemovalTimeout = 5 * time.Second

// reconcileUncertainRemoval settles the client cache after a link removal
// whose final transaction returned an error. The error can be a lost COMMIT
// reply for a transaction that PostgreSQL committed or still runs, and then the
// post-commit eviction never runs. After the pending delete is settled, the
// link row is the authority: a missing row evicts the cached client, and a
// present row (a rollback, or a newer link) keeps the cache, because client()
// compares the credential revision. It also evicts when the outcome stays
// unknown, because the delete can still commit; the next client lookup reads
// the row and rebuilds the client of a link that still exists.
func (l *Links) reconcileUncertainRemoval(ctx context.Context, orgID string) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), uncertainRemovalTimeout)
	defer cancel()
	err := l.awaitPendingLinkDelete(ctx, orgID)
	// Observe the cache after the wait. A lookup that ran during it still read
	// the row of the pending delete and can have cached that client.
	observed, hadObserved := l.cachedEntry(orgID)
	var found bool
	if err == nil {
		// A new statement sees a link that replaced the removed one.
		_, found, err = l.Get(ctx, l.svc.DB.Pool, orgID)
	}
	switch {
	case err != nil:
		l.evictObserved(orgID, observed, hadObserved)
		l.svc.Logger.WarnContext(ctx, "ownsand_link_removal_reconcile_failed", slog.String("organization_id", orgID), slog.Any("error", err))
	case !found:
		l.evictObserved(orgID, observed, hadObserved)
		l.svc.Logger.WarnContext(ctx, "ownsand_link_removal_commit_reply_lost", slog.String("organization_id", orgID))
	}
}

// awaitPendingLinkDelete returns after PostgreSQL has settled a transaction
// that deletes the link of an organization. A plain read does not wait for it
// and still sees the row. FOR KEY SHARE conflicts with the delete, and READ
// COMMITTED lets the statement continue after that transaction ends.
func (l *Links) awaitPendingLinkDelete(ctx context.Context, orgID string) error {
	return l.svc.DB.InTx(ctx, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, "SELECT 1 FROM ownsand_links WHERE organization_id = $1 FOR KEY SHARE", orgID)
		return err
	})
}

// Reencrypt reseals the stored keys whose key is not the primary key of
// ring. The daily job calls it with the service keyring.
func (l *Links) Reencrypt(ctx context.Context, ring *secrets.Keyring) (int64, error) {
	s := l.svc
	rows, err := s.DB.Pool.Query(ctx, "SELECT organization_id::text, api_key_key_id, api_key_ciphertext FROM ownsand_links WHERE api_key_key_id <> $1", ring.PrimaryKeyID())
	if err != nil {
		return 0, err
	}
	type row struct {
		org    string
		sealed secrets.Sealed
	}
	todo, err := pgx.CollectRows(rows, func(rr pgx.CollectableRow) (row, error) {
		var r row
		if err := rr.Scan(&r.org, &r.sealed.KeyID, &r.sealed.Ciphertext); err != nil {
			return row{}, err
		}
		return r, nil
	})
	if err != nil {
		return 0, err
	}
	var n int64
	for _, r := range todo {
		out, changed, err := ring.Reseal(r.sealed, associatedData(r.org))
		if err != nil {
			s.Logger.WarnContext(ctx, "reencrypt_failed", slog.String("table", "ownsand_links"), slog.String("organization_id", r.org), slog.Any("error", err))
			continue
		}
		if !changed {
			continue
		}
		// The ciphertext condition skips a key that was replaced after the
		// scan: a replacement on an instance that still has the old primary
		// key keeps api_key_key_id, and its new value must stay.
		tag, err := s.DB.Pool.Exec(ctx, "UPDATE ownsand_links SET api_key_key_id = $2, api_key_ciphertext = $3 WHERE organization_id = $1 AND api_key_key_id = $4 AND api_key_ciphertext = $5",
			r.org, out.KeyID, out.Ciphertext, r.sealed.KeyID, r.sealed.Ciphertext)
		if err != nil {
			return n, err
		}
		n += tag.RowsAffected()
	}
	return n, nil
}

// Handler serves OwnSandLinkService.
type Handler struct{ links *Links }

var _ sandrunv1connect.OwnSandLinkServiceHandler = (*Handler)(nil)

func validateAPIKey(key string) error {
	if !strings.HasPrefix(key, ownsandAPIKeyPrefix) || len(key) > maxAPIKeyLength || len(key) <= len(ownsandAPIKeyPrefix) {
		return api.ErrInvalidf("invalid ownsand_api_key: must be an OwnSand organization API key (osk_...)")
	}
	for i := 0; i < len(key); i++ {
		if key[i] <= ' ' || key[i] >= 0x7f {
			return api.ErrInvalidf("invalid ownsand_api_key: must be an OwnSand organization API key (osk_...)")
		}
	}
	return nil
}

// preconditionWithDetail returns failed_precondition with a typed error detail
// that the console reads to tell conflicts of one code apart. Encoding an empty
// message cannot fail, and a missing detail only loses the hint, so the error
// stays failed_precondition either way.
func preconditionWithDetail(msg string, detail proto.Message) error {
	err := api.ErrPrecondition(msg)
	if d, derr := connect.NewErrorDetail(detail); derr == nil {
		err.(*connect.Error).AddDetail(d)
	}
	return err
}

// errLinkAlreadyExists is the failed_precondition of a create_only request that
// found a link.
func errLinkAlreadyExists() error {
	return preconditionWithDetail("the organization already has an OwnSand link; replace its key instead", &sandrunv1.OwnSandLinkAlreadyExists{})
}

// errLinkRemovalInProgress is the failed_precondition for a link that SandRun
// is removing. Its detail separates it from a changed link.
func errLinkRemovalInProgress() error {
	return preconditionWithDetail("the OwnSand link is being removed", &sandrunv1.OwnSandLinkRemovalInProgress{})
}

// SetOwnSandLink validates the key with OwnSand ListDevices before it stores
// it, so a stored link always matches its key.
func (h *Handler) SetOwnSandLink(ctx context.Context, req *connect.Request[sandrunv1.SetOwnSandLinkRequest]) (*connect.Response[sandrunv1.SetOwnSandLinkResponse], error) {
	l := h.links
	s := l.svc
	c, err := s.Authorize(ctx, s.DB.Pool, req.Msg.GetOrganizationId(), authz.ActionManageIntegrations)
	if err != nil {
		return nil, err
	}
	ownsandOrg, err := api.NormalizeID("ownsand_organization_id", req.Msg.GetOwnsandOrganizationId())
	if err != nil {
		return nil, err
	}
	key := req.Msg.GetOwnsandApiKey()
	if err := validateAPIKey(key); err != nil {
		return nil, err
	}
	var expectedID string
	if req.Msg.ExpectedOwnsandLinkId != nil {
		expectedID, err = api.NormalizeID("expected_ownsand_link_id", req.Msg.GetExpectedOwnsandLinkId())
		if err != nil {
			return nil, err
		}
	}
	createOnly := req.Msg.GetCreateOnly()
	if createOnly && req.Msg.ExpectedOwnsandLinkId != nil {
		return nil, api.ErrInvalidf("create_only cannot be combined with expected_ownsand_link_id")
	}
	existing, ok, err := l.Get(ctx, s.DB.Pool, c.OrganizationID)
	if err != nil {
		return nil, s.Internal(ctx, "load ownsand link", err)
	}
	if createOnly && ok {
		return nil, errLinkAlreadyExists()
	}
	if expectedID != "" && (!ok || existing.LinkID != expectedID) {
		return nil, api.ErrPrecondition("the OwnSand link changed; refresh and try again")
	}
	if ok && existing.OwnSandOrganizationID != ownsandOrg {
		return nil, api.ErrPrecondition("the organization is linked to another OwnSand organization; remove the link first")
	}
	if ok && existing.Removing {
		return nil, errLinkRemovalInProgress()
	}
	if err := s.AllowOwnSandLinkValidation(ctx, c.UserID); err != nil {
		return nil, err
	}
	// The validation client is not cached and does not mark the stored link
	// invalid: a wrong new key says nothing about the stored one.
	inner, err := l.factory.New(ownsandOrg, key)
	if err != nil {
		return nil, s.Internal(ctx, "build ownsand client", err)
	}
	if _, err := l.instrument(c.OrganizationID, inner, nil).ListDevices(ctx); err != nil {
		code := connect.CodeOf(err)
		// Only a wire error proves that OwnSand rejected the key. The Connect
		// client also reports an intermediary's plain HTTP 401 as
		// unauthenticated, which says nothing about the submitted key.
		if code == connect.CodeUnauthenticated && !connect.IsWireError(err) {
			s.Logger.WarnContext(ctx, "ownsand_link_validation_unauthenticated_without_wire_error",
				slog.String("organization_id", c.OrganizationID), slog.String("ownsand_organization_id", ownsandOrg))
			code = connect.CodeUnavailable
		}
		switch code {
		case connect.CodeUnauthenticated:
			return nil, api.ErrInvalidf("invalid ownsand_api_key: OwnSand rejected the key")
		case connect.CodeNotFound, connect.CodePermissionDenied:
			return nil, api.ErrInvalidf("invalid ownsand_api_key: the key does not belong to OwnSand organization %s", ownsandOrg)
		case connect.CodeUnavailable, connect.CodeDeadlineExceeded:
			return nil, api.ErrUnavailable("OwnSand is unavailable; try again")
		}
		return nil, s.Internal(ctx, "validate ownsand link", err)
	}
	sealed, err := s.Secrets.Seal([]byte(key), associatedData(c.OrganizationID))
	if err != nil {
		return nil, s.Internal(ctx, "encrypt ownsand api key", err)
	}
	revision := api.NewID()
	var out Link
	err = s.DB.InTx(ctx, func(tx pgx.Tx) error {
		l.forgetAfterKeyWrite(tx, c.OrganizationID)
		// Lock the organization before sampling time, including when no link
		// row exists. The key validation can take long, so the caller's
		// permission is checked again under the lock.
		if err := h.lockAuthorized(ctx, tx, c); err != nil {
			return err
		}
		now := s.NowUTC()
		active := int16(sandrunv1.OwnSandLinkState_OWN_SAND_LINK_STATE_ACTIVE)
		if expectedID != "" {
			tag, err := tx.Exec(ctx, `UPDATE ownsand_links
				SET state = $3, api_key_key_id = $4, api_key_ciphertext = $5,
					credential_set_time = GREATEST($6, create_time, credential_set_time), credential_revision = $8
				WHERE organization_id = $1 AND ownsand_organization_id = $2 AND ownsand_link_id = $7 AND NOT removing`,
				c.OrganizationID, ownsandOrg, active, sealed.KeyID, sealed.Ciphertext, now, expectedID, revision)
			if err != nil {
				return err
			}
			if tag.RowsAffected() == 0 {
				// The target is missing or different, or it started its
				// removal after the pre-check. Read it under the lock to tell
				// the removal apart from a changed link.
				cur, found, err := l.Get(ctx, tx, c.OrganizationID)
				if err != nil {
					return err
				}
				if found && cur.LinkID == expectedID && cur.OwnSandOrganizationID == ownsandOrg && cur.Removing {
					return errLinkRemovalInProgress()
				}
				return api.ErrPrecondition("the OwnSand link changed; refresh and try again")
			}
		} else if createOnly {
			// A plain insert that leaves a competing link untouched: another
			// request can commit a link while the key validation was pending.
			tag, err := tx.Exec(ctx, `INSERT INTO ownsand_links (ownsand_link_id, organization_id, ownsand_organization_id, state, api_key_key_id, api_key_ciphertext, credential_set_time, create_time, credential_revision)
				VALUES ($7, $1, $2, $3, $4, $5, $6, $6, $8)
				ON CONFLICT (organization_id) DO NOTHING`,
				c.OrganizationID, ownsandOrg, active, sealed.KeyID, sealed.Ciphertext, now, api.NewID(), revision)
			if db.IsUniqueViolation(err) {
				return api.ErrAlreadyExists("another SandRun organization links this OwnSand organization")
			}
			if err != nil {
				return err
			}
			if tag.RowsAffected() == 0 {
				return errLinkAlreadyExists()
			}
		} else {
			_, err := tx.Exec(ctx, `INSERT INTO ownsand_links (ownsand_link_id, organization_id, ownsand_organization_id, state, api_key_key_id, api_key_ciphertext, credential_set_time, create_time, credential_revision)
				VALUES ($7, $1, $2, $3, $4, $5, $6, $6, $8)
				ON CONFLICT (organization_id) DO UPDATE SET state = EXCLUDED.state, api_key_key_id = EXCLUDED.api_key_key_id,
					api_key_ciphertext = EXCLUDED.api_key_ciphertext,
					credential_set_time = GREATEST(EXCLUDED.credential_set_time, ownsand_links.create_time, ownsand_links.credential_set_time),
					credential_revision = EXCLUDED.credential_revision
				WHERE ownsand_links.ownsand_organization_id = EXCLUDED.ownsand_organization_id AND NOT ownsand_links.removing`,
				c.OrganizationID, ownsandOrg, active, sealed.KeyID, sealed.Ciphertext, now, api.NewID(), revision)
			if db.IsUniqueViolation(err) {
				return api.ErrAlreadyExists("another SandRun organization links this OwnSand organization")
			}
			if err != nil {
				return err
			}
		}
		lk, ok, err := l.Get(ctx, tx, c.OrganizationID)
		if err != nil {
			return err
		}
		if ok && lk.OwnSandOrganizationID == ownsandOrg && lk.Removing && lk.CredentialRevision != revision {
			return errLinkRemovalInProgress()
		}
		if !ok || lk.OwnSandOrganizationID != ownsandOrg || lk.CredentialRevision != revision {
			return api.ErrPrecondition("the OwnSand link changed meanwhile; try again")
		}
		out = lk
		return s.WriteAudit(ctx, tx, api.AuditEvent{
			OrganizationID: c.OrganizationID, Action: sandrunv1.AuditAction_AUDIT_ACTION_OWNSAND_LINK_SET, Actor: c.Principal,
			TargetKind: sandrunv1.AuditTargetKind_AUDIT_TARGET_KIND_OWNSAND_LINK, TargetID: lk.LinkID,
		})
	})
	if err != nil {
		return nil, s.Internal(ctx, "set ownsand link", err)
	}
	s.Logger.InfoContext(ctx, "ownsand_link_set", slog.String("organization_id", c.OrganizationID), slog.String("ownsand_organization_id", ownsandOrg))
	s.WorkChanged(c.OrganizationID)
	return connect.NewResponse(&sandrunv1.SetOwnSandLinkResponse{Link: out.proto()}), nil
}

func (h *Handler) GetOwnSandLink(ctx context.Context, req *connect.Request[sandrunv1.GetOwnSandLinkRequest]) (*connect.Response[sandrunv1.GetOwnSandLinkResponse], error) {
	s := h.links.svc
	c, err := s.Authorize(ctx, s.DB.Pool, req.Msg.GetOrganizationId(), authz.ActionRead)
	if err != nil {
		return nil, err
	}
	lk, ok, err := h.links.Get(ctx, s.DB.Pool, c.OrganizationID)
	if err != nil {
		return nil, s.Internal(ctx, "get ownsand link", err)
	}
	resp := &sandrunv1.GetOwnSandLinkResponse{}
	if ok {
		resp.Link = lk.proto()
	}
	return connect.NewResponse(resp), nil
}

// lockAuthorized locks the organization of a link mutation and repeats the
// role check of its first Authorize, so a role or membership change that
// committed since then stops the mutation.
func (h *Handler) lockAuthorized(ctx context.Context, tx pgx.Tx, c api.Caller) error {
	if err := api.LockOrganization(ctx, tx, c.OrganizationID); err != nil {
		return err
	}
	return h.links.svc.RecheckMembershipLocked(ctx, tx, c, authz.ActionManageIntegrations)
}

// RemoveOwnSandLink marks the link as being removed (dispatch stops), runs
// the Prepare hooks (the work layer deletes the runners), then deletes the
// link and its key in a transaction that also runs the InTx hooks (the work
// layer ends the queued requests with CANCELED). The handler checks the
// caller's permission again before the Prepare hooks and in the final
// transaction. On failure it keeps the link and tries to release its claim.
func (h *Handler) RemoveOwnSandLink(ctx context.Context, req *connect.Request[sandrunv1.RemoveOwnSandLinkRequest]) (*connect.Response[sandrunv1.RemoveOwnSandLinkResponse], error) {
	l := h.links
	s := l.svc
	c, err := s.Authorize(ctx, s.DB.Pool, req.Msg.GetOrganizationId(), authz.ActionManageIntegrations)
	if err != nil {
		return nil, err
	}
	expectedID := req.Msg.ExpectedOwnsandLinkId
	if expectedID != nil {
		id, err := api.NormalizeID("expected_ownsand_link_id", *expectedID)
		if err != nil {
			return nil, err
		}
		expectedID = &id
	}
	if err := s.DB.CheckOwnSandTeardownAdmission(ctx); err != nil {
		return nil, s.Internal(ctx, "check OwnSand teardown admission", err)
	}
	claim, err := l.ClaimRemoval(ctx, c.OrganizationID, expectedID)
	if err != nil {
		return nil, s.Internal(ctx, "claim ownsand link removal", err)
	}
	if !claim.HasLink() {
		return nil, api.ErrNotFound("OwnSand link")
	}

	committed := false
	cleanupCtx, stop := l.WatchRemoval(ctx, claim)
	defer func() {
		if !committed {
			stop()
			l.ReleaseRemoval(ctx, claim)
		}
	}()
	// The claim can wait for the link row. Check the permission again before
	// the first hook deletes anything.
	if err := s.DB.InTx(cleanupCtx, func(tx pgx.Tx) error { return h.lockAuthorized(cleanupCtx, tx, c) }); err != nil {
		s.Logger.WarnContext(ctx, "ownsand_link_removal_recheck_failed", slog.String("organization_id", c.OrganizationID), slog.Any("error", err))
		return nil, s.Internal(ctx, "check ownsand link removal permission", err)
	}
	for _, hook := range l.hooks {
		if hook.Prepare == nil {
			continue
		}
		if err := api.CheckTeardown(cleanupCtx); err != nil {
			return nil, s.Internal(ctx, "check ownsand link removal", err)
		}
		if err := hook.Prepare(cleanupCtx, c.OrganizationID); err != nil {
			s.Logger.WarnContext(ctx, "ownsand_link_removal_prepare_failed", slog.String("hook", hook.Name), slog.String("organization_id", c.OrganizationID), slog.Any("error", err))
			return nil, s.Internal(ctx, "prepare ownsand link removal", err)
		}
	}
	var afterCommit []func(context.Context)
	err = db.InTxWithContexts(cleanupCtx, ctx, s.DB.Pool.Begin, func(tx pgx.Tx) error {
		if err := h.lockAuthorized(cleanupCtx, tx, c); err != nil {
			return err
		}
		if err := l.CheckRemoval(cleanupCtx, tx, claim); err != nil {
			return err
		}
		if err := stop(); err != nil {
			return err
		}
		for _, hook := range l.hooks {
			if hook.InTx == nil {
				continue
			}
			after, err := hook.InTx(ctx, tx, c.OrganizationID)
			if err != nil {
				return fmt.Errorf("ownsand link removal hook %s: %w", hook.Name, err)
			}
			if after != nil {
				afterCommit = append(afterCommit, after)
			}
		}
		if _, err := tx.Exec(ctx, "DELETE FROM ownsand_links WHERE ownsand_link_id = $1", claim.linkID); err != nil {
			return err
		}
		return s.WriteAudit(ctx, tx, api.AuditEvent{
			OrganizationID: c.OrganizationID, Action: sandrunv1.AuditAction_AUDIT_ACTION_OWNSAND_LINK_REMOVED, Actor: c.Principal,
			TargetKind: sandrunv1.AuditTargetKind_AUDIT_TARGET_KIND_OWNSAND_LINK, TargetID: claim.linkID,
		})
	})
	if err != nil {
		s.Logger.WarnContext(ctx, "ownsand_link_removal_failed", slog.String("organization_id", c.OrganizationID), slog.Any("error", err))
		l.reconcileUncertainRemoval(ctx, c.OrganizationID)
		return nil, s.Internal(ctx, "remove ownsand link", err)
	}
	committed = true
	l.forget(c.OrganizationID)
	for _, after := range afterCommit {
		after(context.WithoutCancel(ctx))
	}
	s.Logger.InfoContext(ctx, "ownsand_link_removed", slog.String("organization_id", c.OrganizationID))
	return connect.NewResponse(&sandrunv1.RemoveOwnSandLinkResponse{}), nil
}
