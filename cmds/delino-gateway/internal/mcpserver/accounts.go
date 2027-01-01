// SPDX-License-Identifier: Apache-2.0

package mcpserver

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/delinoio/mono/cmds/delino-gateway/internal/connect"
	"github.com/delinoio/mono/oss-servers/gateway"
	"github.com/delinoio/mono/oss-servers/gateway/plans"
	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type sessionState string

const (
	// waitingForPerson means that the page is open.
	waitingForPerson sessionState = "waiting_for_person"
	// checking means that the person submitted the page. The gateway saves the
	// key and then checks it.
	checking  sessionState = "checking"
	completed sessionState = "completed"
	failed    sessionState = "failed"
	expired   sessionState = "expired"
	cancelled sessionState = "cancelled"
)

func (sessionState) EnumValues() []string {
	return []string{string(waitingForPerson), string(checking), string(completed), string(failed), string(expired), string(cancelled)}
}

// connection is the public state of a session.
type connection struct {
	Session string
	State   sessionState
	// URL is the page for the person while the state is waiting_for_person.
	URL           string     `json:",omitempty"`
	ExpiresAt     *time.Time `json:",omitempty"`
	BrowserOpened bool       `json:",omitempty"`
	KeyURL        string     `json:",omitempty"`
	PolicyURL     string     `json:",omitempty"`
	Instructions  string
	Result        *connect.Result `json:",omitempty"`
	Error         string          `json:",omitempty"`
}

type session struct {
	connection
	cancel  context.CancelFunc
	changed chan struct{} // Closed and replaced at each change of the state.
	ended   time.Time
}

const (
	maxOpenSessions = 4
	maxSessions     = 32
)

func (s *Server) update(c *session, change func(*connection)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	change(&c.connection)
	if c.State != waitingForPerson && c.State != checking && c.ended.IsZero() {
		c.ended = s.cfg.now()
	}
	close(c.changed)
	c.changed = make(chan struct{})
}

// begin opens the page and finishes the connection in the background. The key
// exists only in this process and in the one call of connect.
func (s *Server) begin(form connect.Page, service connect.Service, options connect.KeyOptions, oauth bool, save func(context.Context, connect.Account) connect.Result) (connection, error) {
	if oauth {
		options.Label = cmp.Or(options.Label, "delino-gateway "+form.Account)
		authorization, err := connect.NewAuthorization(options)
		if err != nil {
			return connection{}, err
		}
		form.Authorization = authorization
	}
	timeout := cmp.Or(s.cfg.formTimeout, connect.FormTimeout)
	// The lock covers the count and the entry, so that a burst of calls cannot
	// open more pages than permitted.
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ctx.Err() != nil {
		return connection{}, errors.New("the server is stopping")
	}
	open, oldest := 0, ""
	for id, c := range s.sessions {
		if c.ended.IsZero() {
			open++
		} else if oldest == "" || c.ended.Before(s.sessions[oldest].ended) {
			oldest = id
		}
	}
	if open >= maxOpenSessions {
		return connection{}, errors.New("too many pages are open. Finish or cancel one with cancel_account_connection")
	}
	if len(s.sessions) >= maxSessions {
		delete(s.sessions, oldest)
	}
	page, err := connect.OpenForm(form, timeout)
	if err != nil {
		return connection{}, err
	}
	ctx, cancel := context.WithCancel(s.ctx)
	ends := s.cfg.now().Add(timeout).UTC()
	c := &session{cancel: cancel, changed: make(chan struct{}), connection: connection{
		Session: uuid.NewString(), State: waitingForPerson, URL: page.URL(), ExpiresAt: &ends, KeyURL: service.KeyURL, PolicyURL: service.PolicyURL,
		Instructions: "Ask the person to open URL in a browser on this computer. The person pastes the key there and states that the account is their own. Do not ask for the key here. Then call get_account_connection with Session.",
	}}
	if oauth {
		c.Instructions = "Ask the person to open URL in a browser on this computer, to state that the account is their own and to approve the key at OpenRouter. Then call get_account_connection with Session."
	}
	if s.cfg.OpenBrowser != nil {
		c.BrowserOpened = s.cfg.OpenBrowser(c.URL) == nil
	}
	s.sessions[c.Session] = c
	s.workers.Go(func() {
		defer cancel()
		defer page.Close()
		entry, err := page.Wait(ctx)
		if err != nil {
			// Close before the state changes, so that a caller that sees the end
			// of the session also finds the page closed.
			page.Close()
			s.update(c, func(c *connection) {
				c.URL, c.Instructions = "", "The gateway saved nothing. Call the first tool again to open a new page."
				switch {
				case errors.Is(err, context.Canceled):
					c.State = cancelled
				case errors.Is(err, connect.ErrExpired):
					c.State = expired
				default:
					c.State, c.Error = failed, err.Error()
				}
			})
			return
		}
		if !entry.OwnAccount {
			entry.Reply(false, "Nothing was saved, because the statement about the account is missing.")
			s.update(c, func(c *connection) {
				c.State, c.URL, c.Error, c.Instructions = failed, "", "the person did not state that the account is their own", "The gateway saved nothing."
			})
			return
		}
		// The person finished. A cancellation from here on has no effect: the
		// state leaves waiting_for_person before the save starts, and the calls
		// below use s.ctx, because a cancellation can arrive before this update.
		// Only the end of the server stops them, so that no outcome stays unknown.
		s.update(c, func(c *connection) {
			c.State, c.URL, c.Instructions = checking, "", "The person submitted the page. The gateway saves the key and checks it. Call get_account_connection again."
		})
		result := save(s.ctx, connect.Account{Name: form.Account, Key: entry.Key, Issued: oauth})
		if result.Status == connect.Failed {
			entry.Reply(false, result.Failure())
		} else {
			entry.Reply(true, "The gateway saved the key encrypted. Your assistant can now see the status of the account.")
			s.update(c, func(c *connection) {
				c.Instructions = "The gateway saved the key and checks it. Call get_account_connection again."
			})
		}
		results := []connect.Result{result}
		s.connector.Check(s.ctx, results, true)
		results[0].NextSteps = s.steps(results[0].NextSteps)
		s.update(c, func(c *connection) {
			c.State, c.URL, c.Result, c.Instructions = completed, "", &results[0], "See Result.Status and Result.NextSteps."
			if results[0].Status == connect.Failed {
				c.State = failed
			}
		})
	})
	return c.connection, nil
}

// serviceView is a service that connect_account accepts.
type serviceView struct {
	Service, Name string
	Subscription  bool
	KeyURL        string       `json:",omitempty"`
	PolicyURL     string       `json:",omitempty"`
	UsageReports  bool         `json:",omitempty"`
	SignIn        bool         `json:",omitempty"`
	Plans         []plans.Plan `json:",omitempty"`
}

type listAccountsInput struct {
	Name string `json:"name,omitempty" jsonschema:"name of one account"`
}

type accountsOutput struct {
	Accounts  []connect.Report
	Total     int
	Truncated bool `json:",omitempty"`
}

type searchInput struct {
	Query             string `json:"query,omitempty" jsonschema:"name or ID of a provider or plan, such as opencode"`
	SubscriptionsOnly bool   `json:"subscriptions_only,omitempty"`
	Limit             int    `json:"limit,omitempty"`
}

type servicesOutput struct {
	Services  []serviceView
	Total     int
	Truncated bool `json:",omitempty"`
}

func (s *Server) registerAccountsRead() {
	read(s, tool{name: "list_accounts", title: "List accounts", description: "List the connected AI accounts with status, pools, plan windows, renewal date, fee, value at list prices, models and what each one needs next. Status is active, waiting_for_reset, reconnect_needed, exhausted or unknown."},
		func(ctx context.Context, in listAccountsInput) (accountsOutput, error) {
			reports, err := s.reports(ctx, in.Name)
			if err != nil {
				return accountsOutput{}, err
			}
			items, total, cut := page(reports, 0)
			return accountsOutput{items, total, cut}, nil
		})
	read(s, tool{name: "search_services", title: "Search services", description: "Find AI services and subscription plans that an account can be connected from, with the page where the person creates a key and the policy of the provider."},
		func(ctx context.Context, in searchInput) (servicesOutput, error) {
			found, err := connect.Services(ctx, s.cfg, in.Query)
			if err != nil {
				return servicesOutput{}, err
			}
			views := []serviceView{}
			for _, f := range found {
				if f.Subscription || !in.SubscriptionsOnly {
					views = append(views, serviceView{f.ID, f.Name, f.Subscription, f.KeyURL, f.PolicyURL, f.Reports, f.ID == connect.OpenRouterService, f.Plans})
				}
			}
			items, total, cut := page(views, in.Limit)
			return servicesOutput{items, total, cut}, nil
		})
}

type connectAccountInput struct {
	Service string `json:"service" jsonschema:"service from search_services"`
	Name    string `json:"name" jsonschema:"new name for this account, such as go-1. The name of an existing account replaces its key"`
	Pool    string `json:"pool" jsonschema:"pool of the person. The call creates it when it does not exist"`
	Tier    *int   `json:"tier,omitempty" jsonschema:"a higher tier serves only when no account of a lower tier can. Default: 0 for a subscription and 1 for a metered key"`
	Plan    string `json:"plan,omitempty" jsonschema:"tier of the subscription, such as Go"`
	FeeUSD  string `json:"fee_usd,omitempty" jsonschema:"fee of one billing cycle as a decimal string"`
	Renews  string `json:"renews,omitempty" jsonschema:"next renewal date as YYYY-MM-DD"`
	SignIn  bool   `json:"sign_in,omitempty" jsonschema:"only for openrouter: the person approves a new key at OpenRouter instead of pasting one"`
	KeyUSD  string `json:"key_limit_usd,omitempty" jsonschema:"only with sign_in: suggested credit limit of the new key"`
}

type connectionInput struct {
	Session string `json:"session" jsonschema:"Session of connect_account or reconnect_account"`
	Wait    *int   `json:"wait_seconds,omitempty" jsonschema:"seconds to wait for a change, from 0 to 50. Default: 25"`
}

type cancelInput struct {
	Session string `json:"session" jsonschema:"Session of connect_account or reconnect_account"`
}

type accountNameInput struct {
	Name         string `json:"name" jsonschema:"name of the account"`
	Confirmation string `json:"confirmation,omitempty" jsonschema:"Confirmation of the preview, after the person agreed"`
}

type reconnectInput struct {
	Name string `json:"name" jsonschema:"name of the account"`
}

type removedAccount struct {
	Name string
	Note string
}

func parsePlan(in connectAccountInput) (*plans.Plan, error) {
	p := plans.Plan{Name: in.Plan, FeeUSD: in.FeeUSD}
	if in.Renews != "" {
		at, err := time.Parse(time.DateOnly, in.Renews)
		if err != nil {
			return nil, errors.New("renews must be a date such as 2030-01-15")
		}
		p.CycleStart = at
	}
	if p.Empty() {
		return nil, nil
	}
	return &p, p.Validate()
}

func (s *Server) registerAccountsManage() {
	add(s, tool{"connect_account", "Connect account", "Connect one of the person's own AI accounts. Opens a one-time page on this computer where the person pastes the key, and returns its address and a Session. The key never passes through this conversation. Then call get_account_connection.", adds, true},
		func(ctx context.Context, _ *mcp.CallToolRequest, in connectAccountInput) (*mcp.CallToolResult, connection, error) {
			plan, err := parsePlan(in)
			if err != nil {
				return nil, connection{}, err
			}
			// A refusal after the person created or approved a key would leave a
			// key that nothing uses.
			if err := gateway.ValidateAccount(in.Name, in.Pool, in.Tier, plan); err != nil {
				return nil, connection{}, err
			}
			service, err := connect.Lookup(ctx, s.cfg, in.Service)
			if err != nil {
				return nil, connection{}, err
			}
			if in.SignIn && service.ID != connect.OpenRouterService || in.KeyUSD != "" && !in.SignIn {
				return nil, connection{}, errors.New("sign_in works only with openrouter, and key_limit_usd only with sign_in")
			}
			target, err := s.cfg.Target(ctx)
			if err != nil {
				return nil, connection{}, err
			}
			form := connect.Page{Service: service.Name, Account: in.Name, Pool: in.Pool, Server: target.URL, KeyURL: service.KeyURL, PolicyURL: service.PolicyURL}
			out, err := s.begin(form, service, connect.KeyOptions{LimitUSD: in.KeyUSD}, in.SignIn, func(ctx context.Context, a connect.Account) connect.Result {
				a.Tier, a.Plan = in.Tier, plan
				return s.connector.Connect(ctx, service, in.Pool, a)
			})
			return nil, out, err
		})
	add(s, tool{"reconnect_account", "Reconnect account", "Replace the key of an account, for example after the provider rejected it. Works like connect_account: the person pastes the new key into a one-time page on this computer. The account can then serve requests again.", writes, true},
		func(ctx context.Context, _ *mcp.CallToolRequest, in reconnectInput) (*mcp.CallToolResult, connection, error) {
			existing, err := s.connector.Find(ctx, in.Name)
			if err != nil {
				return nil, connection{}, err
			}
			target, err := s.cfg.Target(ctx)
			if err != nil {
				return nil, connection{}, err
			}
			form := connect.Page{Service: cmp.Or(existing.Service.Name, "provider"), Account: existing.Name, Pool: strings.Join(existing.Pools, ", "), Server: target.URL, KeyURL: existing.Service.KeyURL, PolicyURL: existing.Service.PolicyURL, Replace: true}
			out, err := s.begin(form, existing.Service, connect.KeyOptions{}, false, func(ctx context.Context, a connect.Account) connect.Result {
				return s.connector.Reconnect(ctx, existing, a, true) // The page requires the statement.
			})
			return nil, out, err
		})
	read(s, tool{name: "get_account_connection", title: "Get account connection", description: "Wait for the person to finish the page of connect_account or reconnect_account and return the state. completed has the result with the status of the account and the next steps. Call it again while the state is waiting_for_person or checking."},
		func(ctx context.Context, in connectionInput) (connection, error) {
			wait := 25 * time.Second
			if in.Wait != nil {
				wait = min(time.Duration(max(*in.Wait, 0))*time.Second, maxWait)
			}
			return s.await(ctx, in.Session, wait)
		})
	add(s, tool{"cancel_account_connection", "Cancel account connection", "Close the page of a session. The gateway then saves nothing. It has no effect after the person submitted the page.", writes, false},
		func(ctx context.Context, _ *mcp.CallToolRequest, in cancelInput) (*mcp.CallToolResult, connection, error) {
			s.mu.Lock()
			if c := s.sessions[in.Session]; c != nil && c.State == waitingForPerson {
				c.cancel()
			}
			s.mu.Unlock()
			out, err := s.await(ctx, in.Session, 5*time.Second)
			return nil, out, err
		})
	add(s, tool{"remove_account", "Remove account", "Delete an account's key from the gateway and remove the account from its pools. Needs the approval of the person. The key stays valid at the provider.", destroys, false},
		func(ctx context.Context, req *mcp.CallToolRequest, in accountNameInput) (*mcp.CallToolResult, gated[removedAccount], error) {
			if in.Name == "" {
				return nil, gated[removedAccount]{}, errors.New("name is empty. Call list_accounts to see the names")
			}
			account, err := s.connector.Removal(ctx, in.Name)
			if err != nil {
				return nil, gated[removedAccount]{}, err
			}
			for _, f := range account.Failures {
				s.cfg.Logger.Warn("preview read failed", "tool", "remove_account", "action", f.Action, "code", f.Code)
			}
			p := preview{Summary: "Remove the account " + account.Name + " from the gateway?", Details: []string{"Its key is deleted from the gateway.", "Pools: " + cmp.Or(quoted(account.Pools), "none")}}
			p.Details = append(p.Details, aliasEffects(account)...)
			if !account.Mine {
				p.Details = append(p.Details, "This account belongs to another person.")
			}
			confirmation := in.Confirmation
			in.Confirmation = ""
			state := []any{account.Providers, account.Pools, account.Mine, account.AliasesUnknown, account.Deleted, account.Kept, account.SettingsUnknown, account.DefaultAlias, account.ShadowAlias}
			res, out, ok, err := approve[removedAccount](ctx, s, req, in, state, confirmation, p)
			if err != nil || !ok {
				return res, out, err
			}
			if err := s.connector.Remove(ctx, in.Name); err != nil {
				return nil, out, err
			}
			out.Status, out.Result = statusDone, &removedAccount{in.Name, "The key is still valid at the provider. Ask the person to delete it there."}
			return nil, out, nil
		})
}

// quoted lists names so that one name never reads as two. A name can contain a
// comma.
func quoted(names []string) string {
	out := make([]string, len(names))
	for i, name := range names {
		out[i] = strconv.Quote(name)
	}
	return strings.Join(out, ", ")
}

// aliasEffects tells the person which aliases stop working with the removal.
func aliasEffects(r connect.Removal) []string {
	if r.AliasesUnknown {
		return []string{"The aliases cannot be read, so this preview does not show which aliases the removal deletes or whether it clears the default or shadow alias."}
	}
	var out []string
	if len(r.Deleted) > 0 {
		out = append(out, "Aliases that are deleted, so requests for them fail: "+quoted(r.Deleted))
	}
	if r.DefaultAlias != "" {
		out = append(out, "The default alias "+strconv.Quote(r.DefaultAlias)+" is cleared, so requests that name no model fail.")
	}
	if r.ShadowAlias != "" {
		out = append(out, "The shadow alias "+strconv.Quote(r.ShadowAlias)+" is cleared, so shadow sampling stops.")
	}
	if r.SettingsUnknown {
		out = append(out, "The settings cannot be read, so this preview does not show whether the removal clears the default or shadow alias.")
	}
	if len(r.Kept) > 0 {
		out = append(out, "Aliases that are kept but lose this account, and serve only while another route or pool account can: "+quoted(r.Kept))
	}
	return out
}

func (s *Server) await(ctx context.Context, id string, wait time.Duration) (connection, error) {
	timer := time.NewTimer(wait)
	defer timer.Stop()
	s.mu.Lock()
	c := s.sessions[id]
	s.mu.Unlock()
	if c == nil {
		return connection{}, errors.New("this session does not exist in this server process. List the accounts to see whether the account was saved")
	}
	s.mu.Lock()
	out, changed := c.connection, c.changed
	s.mu.Unlock()
	if !slices.Contains([]sessionState{waitingForPerson, checking}, out.State) {
		return out, nil
	}
	select {
	case <-changed:
	case <-timer.C:
	case <-ctx.Done():
		return out, ctx.Err()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return c.connection, nil
}
