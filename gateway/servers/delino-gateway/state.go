// Package gateway joins the versioned control plane and native inference routes.
package gateway

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"time"

	"github.com/google/uuid"

	"github.com/delinoio/delino-gateway/servers/delino-gateway/catalog"
	"github.com/delinoio/delino-gateway/servers/delino-gateway/config"
	"github.com/delinoio/delino-gateway/servers/delino-gateway/guard"
	"github.com/delinoio/delino-gateway/servers/delino-gateway/hybrid"
	"github.com/delinoio/delino-gateway/servers/delino-gateway/identity"
	"github.com/delinoio/delino-gateway/servers/delino-gateway/keys"
	"github.com/delinoio/delino-gateway/servers/delino-gateway/ledger"
	"github.com/delinoio/delino-gateway/servers/delino-gateway/metering"
	"github.com/delinoio/delino-gateway/servers/delino-gateway/monitor"
	"github.com/delinoio/delino-gateway/servers/delino-gateway/native"
	"github.com/delinoio/delino-gateway/servers/delino-gateway/privacy"
	"github.com/delinoio/delino-gateway/servers/delino-gateway/resources"
	"github.com/delinoio/delino-gateway/servers/delino-gateway/routing"
	"github.com/delinoio/delino-gateway/servers/delino-gateway/secrets"
	"github.com/delinoio/delino-gateway/servers/delino-gateway/store"
)

type gateway struct {
	db                                             *store.DB[state]
	key                                            []byte
	oidc                                           *identity.Verifier
	cloud                                          *hybrid.Client
	stopAttempts                                   int
	requestTTL, auditTTL, usageTTL, idempotencyTTL time.Duration
}

type state struct {
	Identity  identity.State
	Keys      keys.State
	Ledger    ledger.State
	Catalog   catalog.State
	Routing   routing.State
	Usage     metering.State
	Resources resources.State
	Privacy   privacy.State
	Monitor   monitor.State
	Hybrid    hybrid.State
	Spaces    map[string]*space
	Requests  map[string]*trace
	Audit     []audit
}
type audit struct {
	At                                            time.Time
	ID, Actor, Workspace, Action, Target, Outcome string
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
type attempt struct {
	Provider, Key, Model, Reason, Code, Next string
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
}
type credential struct {
	Name, Provider, Account, QuotaGroup string
	Users, Keys, Models                 []string
	Limits                              ledger.Limits
	Status                              secrets.Status
	Revision                            string
	Value                               secrets.Credential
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
	d := json.NewDecoder(bytes.NewReader(input))
	d.DisallowUnknownFields()
	if !bytes.HasPrefix(bytes.TrimSpace(input), []byte("{")) || d.Decode(dst) != nil || d.Decode(new(any)) != io.EOF {
		return errInvalid
	}
	return nil
}
