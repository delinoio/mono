// SPDX-License-Identifier: Apache-2.0

// Package gateway joins the versioned control plane and native inference routes.
package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/delinoio/mono/oss-servers/gateway/catalog"
	"github.com/delinoio/mono/oss-servers/gateway/config"
	"github.com/delinoio/mono/oss-servers/gateway/guard"
	"github.com/delinoio/mono/oss-servers/gateway/hybrid"
	"github.com/delinoio/mono/oss-servers/gateway/identity"
	"github.com/delinoio/mono/oss-servers/gateway/keys"
	"github.com/delinoio/mono/oss-servers/gateway/ledger"
	"github.com/delinoio/mono/oss-servers/gateway/metering"
	"github.com/delinoio/mono/oss-servers/gateway/monitor"
	"github.com/delinoio/mono/oss-servers/gateway/native"
	"github.com/delinoio/mono/oss-servers/gateway/plans"
	"github.com/delinoio/mono/oss-servers/gateway/privacy"
	"github.com/delinoio/mono/oss-servers/gateway/resources"
	"github.com/delinoio/mono/oss-servers/gateway/routing"
	"github.com/delinoio/mono/oss-servers/gateway/schema"
	"github.com/delinoio/mono/oss-servers/gateway/secrets"
	"github.com/delinoio/mono/oss-servers/gateway/store"
)

type installationStore interface {
	Close()
	Ping(context.Context) error
	View(context.Context, func(*state) error) error
	Update(context.Context, func(*state) error) error
	UpdateTx(context.Context, func(pgx.Tx, *state) error) error
	LoadDocument(context.Context, string, string) (store.Document, bool, error)
	SaveDocument(context.Context, string, store.Document) error
}

type gateway struct {
	playgroundInfer http.HandlerFunc
	allowInference  func(context.Context, string) (bool, error)
	recordInference InferenceRecorder
	guardWork       admissionGuardWork
	// inspectRequest replaces prepared inspection during admission tests.
	inspectRequest func(context.Context, native.Request, *guard.PreparedRequest) ([]byte, []guard.Event, error)
	// drain ends when the server starts to shut down. It is nil outside serve.
	drain                   context.Context
	billing                 []billingSource
	db                      installationStore
	key                     []byte
	oidc                    *identity.Verifier
	passwordKDF, archiveKDF keyDerivation
	passwordAttempts        passwordAttempts
	trustedProxy            bool
	cloud                   *hybrid.Client
	stopAttempts            int
	// auditLimit replaces maxUnboundedAudit in tests.
	auditLimit int
	reference  referenceData
	// modelsDev is the source of the daily download. It is empty when the
	// download is off. client is nil outside tests.
	modelsDev string
	// publicOrigin is the configured origin of the links that the gateway
	// returns for managed resources. It is empty when links stay relative.
	publicOrigin                                   string
	client                                         *http.Client
	requestTTL, auditTTL, usageTTL, idempotencyTTL time.Duration

	// approved is the provider approval policy of a managed installation. It is
	// nil for a standalone installation.
	approved func(string) bool
}

type state struct {
	PendingActivations map[string]string `json:",omitempty"`
	Identity           identity.State
	Keys               keys.State
	Ledger             ledger.State
	Catalog            catalog.State
	Routing            routing.State
	Usage              metering.State
	Resources          resources.State
	Privacy            privacy.State
	Monitor            monitor.State
	Hybrid             hybrid.State
	Spaces             map[string]*space
	Requests           map[string]*trace
	Audit              []audit
	// Batches attributes the usage that a running batch will report.
	Batches map[string]metering.Record `json:",omitempty"`
	// Responses holds deferred usage until settlement, keyed by proxy response
	// ID or by request ID when the provider supplies no handle.
	Responses map[string]metering.Record `json:",omitempty"`
	// Attribution keeps, for each dispatched request that has not settled, the
	// facts needed to recover the dispatch or rebuild its reconciled usage
	// record after a crash. It stays private to the installation state.
	Attribution map[string]attribution `json:",omitempty"`
	// Refusals holds the totals of refused management calls by action and outcome.
	Refusals map[string]map[string]refusalCount `json:",omitempty"`
}
type audit struct {
	At                                            time.Time
	ID, Actor, Workspace, Action, Target, Outcome string
	// Rejected marks a refused call that changed nothing.
	Rejected bool `json:",omitempty"`
	// Count is set only on a row that audit.list builds from a total.
	Count uint64 `json:",omitempty"`
}
type trace struct {
	ID, Workspace, Key, Child, Run, Alias, Model, Provider, Status string
	At, Deadline                                                   time.Time
	Attempts                                                       []attempt
	Events                                                         []guard.Event
	Estimated, Maximum, MicroUSD, Tokens, DurationMS, FirstMS      int64
	TokensPerSecond                                                float64
	Mock, Shadow, Hit, Unsettled                                   bool
}
type attribution struct {
	Customer string
	Tags     map[string]string
	Price    metering.Price
	// A lost retrieval or cancellation cannot create a separate charge.
	ResponseReport bool `json:",omitempty"`
	// The longest requested cache lifetime can affect a later response report.
	ShortCacheWrite bool `json:",omitempty"`
	LongCacheWrite  bool `json:",omitempty"`
}
type attempt struct {
	Provider, Key, Model, Reason, Code, Next string
	Pool                                     string `json:",omitempty"`
	Status                                   int
	At                                       time.Time
	DurationMS                               int64
}
type space struct {
	Config      settings
	Revisions   config.State
	Credentials map[string]credential
	Cursors     map[string]int
	Epoch       uint64
}
type settings struct {
	Providers                                        map[string]provider
	Aliases                                          map[string]alias
	Policy                                           policy
	Keys, Customers                                  map[string]policy
	Queue                                            ledger.QueuePolicy
	Health                                           routing.HealthConfig
	DefaultAlias                                     string
	TimeoutSeconds, FirstSeconds, IdleSeconds        int
	CacheSeconds, ResourceSeconds                    int
	StoreResults, AllowUnknownPrice, AllowUnverified bool
	ShadowAlias                                      string
	ShadowPercent                                    int
	Pools                                            map[string]pool `json:",omitempty"`
}
type policy struct {
	Key, Customer   string
	Access          routing.Policy
	Limits          ledger.Limits
	Guard           guard.Policy
	Priorities      []string
	TrustedCustomer bool
}
type provider struct {
	Name, BaseURL            string
	Mock, Local, RequiresKey bool
	Steps                    []native.Step
	Limits                   ledger.Limits
	Operations               []string
	Auth                     native.AuthScheme    `json:",omitempty"`
	SessionHeader            native.SessionHeader `json:",omitempty"`
	ForwardUserAgent         bool                 `json:",omitempty"`
}
type credential struct {
	Name, Provider, Account, QuotaGroup string
	Users, Keys, Models                 []string
	Limits                              ledger.Limits
	Status                              secrets.Status
	Revision                            string
	Value                               secrets.Credential
	// Endpoints names further providers that accept the same key, such as the
	// Anthropic format of the same plan.
	Endpoints []string `json:",omitempty"`
	// Owner is the person whose upstream account this is. Only the virtual keys
	// of this person can use it. It is empty for a shared credential.
	Owner       string       `json:",omitempty"`
	Attestation *attestation `json:",omitempty"`
	LastUsed    time.Time    `json:",omitzero"`
	// Registered is when the present owner added the account. Use from before
	// that time can belong to another account with the same name.
	Registered time.Time    `json:",omitzero"`
	ExpiresAt  time.Time    `json:",omitzero"`
	Plan       *plans.Plan  `json:",omitempty"`
	Starts     plans.Starts `json:",omitempty"`
	Usage      planUsage    `json:",omitzero"`
}
type alias struct {
	Name      string
	Routes    []route
	Rules     []routing.Rule
	Strategy  routing.Strategy
	LocalOnly bool
}
type route struct {
	Provider, Key, Model, Version, Region         string
	Pool                                          string `json:",omitempty"`
	Features                                      []string
	Context                                       int64
	Priority, KeyPriority, Weight, TimeoutSeconds int
	RetentionDays                                 *int
	metering.Price
}

func (s *state) space(ws string) *space {
	if s.Spaces == nil {
		s.Spaces = map[string]*space{}
	}
	if s.Spaces[ws] == nil {
		s.Spaces[ws] = &space{Credentials: map[string]credential{}, Cursors: map[string]int{}}
	}
	return s.Spaces[ws]
}
func newID() string { return uuid.Must(uuid.NewV7()).String() }

var errInvalid = errors.New("invalid input")
var errDenied = errors.New("access denied")

func decode(input json.RawMessage, dst any) error {
	// Unlike an action without an input, an absent stored document is a fault.
	if len(input) == 0 {
		return errInvalid
	}
	return schema.Decode(input, dst, errInvalid)
}
