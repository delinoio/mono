// SPDX-License-Identifier: Apache-2.0

package metering

import (
	"encoding/json"
	"errors"
	"maps"
	"math"
	"reflect"
	"sort"
	"strings"
	"time"

	"github.com/delinoio/mono/oss-servers/gateway/schema"
)

var ErrConflict = errors.New("usage already recorded for request")

type Basis string

const (
	Unknown      Basis = "unknown"
	Free         Basis = "free"
	EstimateOnly Basis = "estimated"
	RateCard     Basis = "measured"
	Reported     Basis = "provider"
)

type Record struct {
	ID, Workspace, User, Team, Key      string
	ProviderKey, Model, Alias, Provider string
	Account, Customer, Run              string
	Tags                                map[string]string
	At                                  time.Time
	Usage                               Usage
	Price                               Price
	Estimated, Mock, Shadow             bool
	// WAVChecked is set on pending estimates that apply the empty-chunk check.
	WAVChecked bool `json:",omitempty"`
	Basis      Basis
	MicroUSD   int64
}

// SettlementEstimate reads a pending estimate with the WAV checks required of
// estimates made before the gateway recorded unmeasurable audio.
func (r Record) SettlementEstimate() Usage {
	return r.Usage.withWAVCheck(r.WAVChecked)
}

// State changes belong in the same transaction as the corresponding budget
// settlement. Only the workspace selected by the authenticated caller is read.
type State struct {
	Records       map[string]map[string]Record
	Statements    map[string][]Statement
	StatementSync map[string]map[string]SyncStatus
}

func (s *State) Record(r Record) error {
	if r.ID == "" || r.Workspace == "" || r.At.IsZero() || !r.Usage.valid() || r.Price.Validate() != nil {
		return ErrInvalid
	}
	if r.Mock {
		return nil
	}
	r.At = r.At.UTC()
	cost, known := Cost(r.Usage, r.Price)
	r.MicroUSD = cost
	switch {
	case !known:
		r.Basis = Unknown
	case r.Usage.ChargeUSD != "":
		r.Basis = Reported
	case r.Price.Free:
		r.Basis = Free
	case r.Estimated:
		r.Basis = EstimateOnly
	default:
		r.Basis = RateCard
	}
	if prior, found := s.Records[r.Workspace][r.ID]; found {
		if reflect.DeepEqual(prior, r) {
			return nil
		}
		return ErrConflict
	}
	if s.Records == nil {
		s.Records = make(map[string]map[string]Record)
	}
	if s.Records[r.Workspace] == nil {
		s.Records[r.Workspace] = make(map[string]Record)
	}
	r.Tags = maps.Clone(r.Tags)
	s.Records[r.Workspace][r.ID] = r
	return nil
}

// Resolve records a later provider charge only for an unsettled request.
// The caller must settle the reservation in the same transaction.
func (s *State) Resolve(workspace, id, chargeUSD string) (int64, error) {
	r, ok := s.Records[workspace][id]
	if !ok || chargeUSD == "" {
		return 0, ErrInvalid
	}
	if r.Basis != Unknown {
		return 0, ErrConflict
	}
	r.Usage.ChargeUSD = chargeUSD
	cost, known := Cost(r.Usage, r.Price)
	if !known {
		return 0, ErrInvalid
	}
	r.MicroUSD = cost
	r.Basis = Reported
	s.Records[workspace][id] = r
	return cost, nil
}

// Purge retains unpriced records for reconciliation.
func (s *State) Purge(before time.Time) {
	for _, records := range s.Records {
		for id, r := range records {
			if r.Basis != Unknown && r.At.Before(before) {
				delete(records, id)
			}
		}
	}
	for _, items := range s.StatementSync {
		for id, status := range items {
			if status.From.Before(before) {
				delete(items, id)
			}
		}
	}
	for workspace, statements := range s.Statements {
		kept := statements[:0]
		for _, st := range statements {
			// A partial period cannot establish a full statement delta.
			if !st.From.Before(before) {
				kept = append(kept, st)
			}
		}
		s.Statements[workspace] = kept
	}
}

type Query struct {
	From, To                                        time.Time
	GroupBy, Customer, Account, Provider            string
	Key, Run, Alias, Model, ProviderKey, Team, User string
	Tags                                            map[string]string
}

func (q Query) matches(r Record) bool {
	matches := func(filter, value string) bool { return filter == "" || filter == value }
	return !r.At.Before(q.From) && (q.To.IsZero() || r.At.Before(q.To)) &&
		matches(q.Account, r.Account) && matches(q.Customer, r.Customer) && matches(q.Key, r.Key) &&
		matches(q.Run, r.Run) && matches(q.Provider, r.Provider) && matches(q.Alias, r.Alias) &&
		matches(q.Model, r.Model) && matches(q.ProviderKey, r.ProviderKey) &&
		matches(q.Team, r.Team) && matches(q.User, r.User) && hasTags(r.Tags, q.Tags)
}

func hasTags(tags, filters map[string]string) bool {
	for k, v := range filters {
		if value, ok := tags[k]; !ok || value != v {
			return false
		}
	}
	return true
}

type Totals struct {
	Requests, Tokens, MicroUSD, Unpriced                       int64
	Input, Output, Cached, Reasoning, Images, AudioMS, VideoMS int64
	EstimatedRequests, ReportedRequests, FreeRequests          int64
	ShadowRequests, ShadowMicroUSD                             int64
	CacheWrite                                                 int64
}

// Add accumulates one record. Discard the total on overflow.
func (t *Totals) Add(r Record) error {
	t.Requests++
	if r.Shadow {
		t.ShadowRequests++
	}
	switch r.Basis {
	case Unknown:
		t.Unpriced++
	case EstimateOnly:
		t.EstimatedRequests++
	case Reported:
		t.ReportedRequests++
	case Free:
		t.FreeRequests++
	}
	for _, item := range []struct {
		field *int64
		value int64
	}{
		{&t.Tokens, r.Usage.Tokens()}, {&t.Input, r.Usage.Input}, {&t.Output, r.Usage.Output},
		{&t.Cached, r.Usage.Cached}, {&t.CacheWrite, r.Usage.CacheWrite}, {&t.Reasoning, r.Usage.Reasoning}, {&t.Images, r.Usage.Images},
		{&t.AudioMS, r.Usage.AudioMS}, {&t.VideoMS, r.Usage.VideoMS}, {&t.MicroUSD, r.MicroUSD},
	} {
		if item.value > math.MaxInt64-*item.field {
			return ErrInvalid
		}
		*item.field += item.value
	}
	if r.Shadow {
		t.ShadowMicroUSD += r.MicroUSD
	}
	return nil
}

type Report struct {
	Totals
	Groups map[string]Totals
}

func (s *State) report(workspace string, q Query) (Report, error) {
	var out Report
	group := map[string]func(Record) string{
		"workspace":   func(r Record) string { return r.Workspace },
		"user":        func(r Record) string { return r.User },
		"team":        func(r Record) string { return r.Team },
		"customer":    func(r Record) string { return r.Customer },
		"key":         func(r Record) string { return r.Key },
		"providerkey": func(r Record) string { return r.ProviderKey },
		"model":       func(r Record) string { return r.Model },
		"alias":       func(r Record) string { return r.Alias },
		"provider":    func(r Record) string { return r.Provider },
		"account":     func(r Record) string { return r.Account },
		"run":         func(r Record) string { return r.Run },
	}[strings.ToLower(q.GroupBy)]
	if tag, ok := strings.CutPrefix(q.GroupBy, "tag:"); ok && tag != "" {
		group = func(r Record) string { return r.Tags[tag] }
	}
	if group == nil && q.GroupBy != "" {
		return out, schema.New(ErrInvalid, "/GroupBy", "This value must be workspace, user, team, customer, key, providerkey, model, alias, provider, account, run or tag:NAME.", "")
	}
	out.Groups = make(map[string]Totals)
	for _, r := range s.Records[workspace] {
		if !q.matches(r) {
			continue
		}
		if err := out.Add(r); err != nil {
			return Report{}, err
		}
		if group != nil {
			k := group(r)
			total := out.Groups[k]
			if err := total.Add(r); err != nil {
				return Report{}, err
			}
			out.Groups[k] = total
		}
	}
	return out, nil
}

type Statement struct {
	Account, Provider, Currency string
	From, To                    time.Time
	MicroUSD                    int64
	LastSync                    time.Time
}

type SyncStatus struct {
	From, LastAttempt time.Time
	Failed            bool
}

func (st Statement) syncID() string {
	return st.Account + "@" + st.From.UTC().Format(time.DateOnly)
}

// StatementDue returns the last attempt and whether the interval has elapsed.
// A zero time identifies a period that no worker has tried yet.
func (s *State) StatementDue(ws string, st Statement, now time.Time, interval time.Duration) (time.Time, bool) {
	last := s.StatementSync[ws][st.syncID()].LastAttempt
	return last, last.IsZero() || !now.Before(last.Add(interval))
}

// Persist the attempt before I/O. A stopped worker leaves a failed refresh
// that another replica can claim at the next configured interval.
func (s *State) ClaimStatement(ws string, st Statement, now time.Time, interval time.Duration) bool {
	if _, due := s.StatementDue(ws, st, now, interval); !due {
		return false
	}
	if s.StatementSync == nil {
		s.StatementSync = map[string]map[string]SyncStatus{}
	}
	if s.StatementSync[ws] == nil {
		s.StatementSync[ws] = map[string]SyncStatus{}
	}
	s.StatementSync[ws][st.syncID()] = SyncStatus{From: st.From, LastAttempt: now, Failed: true}
	return true
}

func (s *State) FinishStatement(ws string, st Statement, attempt, now time.Time, ok bool) error {
	id := st.syncID()
	status := s.StatementSync[ws][id]
	if !status.LastAttempt.Equal(attempt) || !ok {
		return nil
	}
	prev, err := s.reconcile(ws, st, false)
	if err != nil {
		return err
	}
	if prev.Statement != nil && prev.Statement.LastSync.After(attempt) {
		return nil
	}
	st.LastSync = now
	if _, err := s.reconcile(ws, st, true); err != nil {
		return err
	}
	status.Failed = false
	s.StatementSync[ws][id] = status
	return nil
}

type Reconciliation struct {
	Sync *SyncStatus
	Report
	Statement     *Statement
	DeltaMicroUSD *int64
}

// Recompute against the full account period on every read so that a later
// settlement updates the delta without another provider statement fetch.
func (s *State) reconcile(workspace string, st Statement, save bool) (Reconciliation, error) {
	var out Reconciliation
	switch {
	case st.Account == "":
		return out, schema.New(ErrInvalid, "/Account", "A statement needs an account.", "Use the Account value of usage.list, such as PROVIDER/ACCOUNT.")
	case st.Currency != "USD":
		return out, schema.New(ErrInvalid, "/Currency", "The currency must be USD.", "")
	case st.From.IsZero():
		return out, schema.New(ErrInvalid, "/From", "A statement needs a start time.", "")
	case !st.From.Before(st.To):
		return out, errPeriod
	case st.MicroUSD < 0:
		return out, schema.New(ErrInvalid, "/MicroUSD", "The amount must not be negative.", "")
	}
	totals, err := s.report(workspace, Query{Account: st.Account, Provider: st.Provider, From: st.From, To: st.To})
	if err != nil {
		return out, err
	}
	out.Report = totals
	if status, ok := s.StatementSync[workspace][st.syncID()]; ok && strings.HasPrefix(st.Account, st.Provider+"/") && status.From.Equal(st.From) && st.To.Equal(st.From.Add(24*time.Hour)) {
		out.Sync = &status
	}
	items := s.Statements[workspace]
	for i, v := range items {
		if st.Account == v.Account && st.Provider == v.Provider && st.Currency == v.Currency && st.From.Equal(v.From) && st.To.Equal(v.To) {
			if save {
				items[i] = st
			} else {
				st = v
			}
			out.Statement = &st
			break
		}
	}
	if out.Statement == nil && save {
		if s.Statements == nil {
			s.Statements = make(map[string][]Statement)
		}
		s.Statements[workspace] = append(items, st)
		out.Statement = &st
	}
	if out.Statement != nil {
		delta := st.MicroUSD - out.MicroUSD
		out.DeltaMicroUSD = &delta
	}
	return out, nil
}

var errPeriod = schema.New(ErrInvalid, "/To", "The end must be after the start.", "")

// StatementInput is the input of billing.get and billing.set.
type StatementInput struct {
	Account, Provider, Currency string
	From, To                    time.Time
	MicroUSD                    *int64
}

func (s *State) Execute(workspace, action string, input json.RawMessage, now time.Time) (any, error) {
	if workspace == "" {
		return nil, ErrInvalid
	}
	switch action {
	case "usage.get", "usage.list":
		var q Query
		if err := schema.Decode(input, &q, ErrInvalid); err != nil {
			return nil, err
		}
		if !q.To.IsZero() && !q.From.Before(q.To) {
			return nil, errPeriod
		}
		if action == "usage.get" {
			return s.report(workspace, q)
		}
		rows := []Record{}
		for _, r := range s.Records[workspace] {
			if q.matches(r) {
				r.Tags = maps.Clone(r.Tags)
				rows = append(rows, r)
			}
		}
		sort.Slice(rows, func(i, j int) bool {
			if rows[i].At.Equal(rows[j].At) {
				return rows[i].ID < rows[j].ID
			}
			return rows[i].At.After(rows[j].At)
		})
		return rows, nil
	case "billing.get", "billing.set":
		var in StatementInput
		if err := schema.Decode(input, &in, ErrInvalid); err != nil {
			return nil, err
		}
		st := Statement{Account: in.Account, Provider: in.Provider, Currency: in.Currency, From: in.From.UTC(), To: in.To.UTC()}
		save := action == "billing.set"
		if save {
			if in.MicroUSD == nil || now.IsZero() {
				return nil, schema.New(ErrInvalid, "/MicroUSD", "This field is required.", "Send the statement total in micro-USD. Zero is valid.")
			}
			st.MicroUSD = *in.MicroUSD
			st.LastSync = now.UTC()
		}
		return s.reconcile(workspace, st, save)
	}
	return nil, ErrInvalid
}
