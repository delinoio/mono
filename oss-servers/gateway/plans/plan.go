// SPDX-License-Identifier: Apache-2.0

// Package plans describes subscription plans: their usage windows, their
// billing cycle and the documented vendor APIs that report the usage.
package plans

import (
	"errors"
	"math/big"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/delinoio/mono/oss-servers/gateway/schema"
)

var ErrInvalid = errors.New("invalid subscription plan")

// Kind names a usage window of a plan.
type Kind string

const (
	FiveHour Kind = "five_hour"
	Daily    Kind = "daily"
	Weekly   Kind = "weekly"
	Monthly  Kind = "monthly"
)

func (Kind) EnumValues() []string { return schema.Names(FiveHour, Daily, Weekly, Monthly) }

// Anchor is the rule for the start of a window.
type Anchor string

const (
	// FirstUse starts a window of fixed length with the first request after the
	// previous window.
	FirstUse Anchor = "first_use"
	// Rolling always looks back over the length of the window.
	Rolling Anchor = "rolling"
	// Calendar starts at midnight: every day, on Monday or on the first day of
	// the month.
	Calendar Anchor = "calendar"
	// Cycle starts each month on the day of the billing cycle.
	Cycle Anchor = "cycle"
)

func (Anchor) EnumValues() []string { return schema.Names(FirstUse, Rolling, Calendar, Cycle) }

type Window struct {
	Kind   Kind
	Anchor Anchor
	// LimitUSD is the allowance at list prices. It is empty when the vendor
	// does not publish one.
	LimitUSD string `json:",omitempty"`
	// TimeZone applies to Calendar. An empty value is UTC.
	TimeZone string `json:",omitempty"`
}

// Plan is what a person pays for an account.
type Plan struct {
	Name   string `json:",omitempty"`
	FeeUSD string `json:",omitempty"` // Per billing cycle.
	// CycleStart is the start of any billing cycle, or a renewal date.
	CycleStart time.Time `json:",omitzero"`
	// CycleMonths is the length of a billing cycle. Zero means one month.
	CycleMonths int      `json:",omitempty"`
	Windows     []Window `json:",omitempty"`
}

func (p Plan) Empty() bool {
	return p.Name == "" && p.FeeUSD == "" && p.CycleStart.IsZero() && p.CycleMonths == 0 && len(p.Windows) == 0
}

var decimal = regexp.MustCompile(`^[0-9]{1,9}(\.[0-9]{1,6})?$`)

// MicroUSD converts a decimal amount. The caller validated it.
func MicroUSD(amount string) int64 {
	r, ok := new(big.Rat).SetString(amount)
	if !ok {
		return 0
	}
	r.Mul(r, big.NewRat(1_000_000, 1))
	return new(big.Int).Quo(r.Num(), r.Denom()).Int64()
}

const amountHint = "Use a decimal string, such as 10 or 13.99."

func (p Plan) Validate() error {
	switch {
	case len(p.Name) > 128 || strings.ContainsAny(p.Name, "\r\n\x00"):
		return schema.New(ErrInvalid, "/Name", "The plan name can have at most 128 bytes in one line.", "")
	case p.FeeUSD != "" && !decimal.MatchString(p.FeeUSD):
		return schema.New(ErrInvalid, "/FeeUSD", "The fee must be a nonnegative amount in USD for one billing cycle.", amountHint)
	case p.CycleMonths < 0 || p.CycleMonths > 36:
		return schema.New(ErrInvalid, "/CycleMonths", "A billing cycle has 1 to 36 months.", "Omit CycleMonths for a monthly plan.")
	case !p.CycleStart.IsZero() && (p.CycleStart.Year() < 2000 || p.CycleStart.Year() > 2200):
		return schema.New(ErrInvalid, "/CycleStart", "This date is not plausible.", "Use the start of the current billing cycle or the next renewal date.")
	}
	for i, w := range p.Windows {
		path := schema.Path("Windows", i)
		switch {
		case !slices.Contains(w.Kind.EnumValues(), string(w.Kind)):
			return schema.OneOf(ErrInvalid, path+"/Kind", w.Kind)
		case slices.ContainsFunc(p.Windows[:i], func(other Window) bool { return other.Kind == w.Kind }):
			return schema.New(ErrInvalid, path+"/Kind", "A plan can have one window of each kind.", "")
		case !slices.Contains(w.Anchor.EnumValues(), string(w.Anchor)):
			return schema.OneOf(ErrInvalid, path+"/Anchor", w.Anchor)
		case w.Kind == FiveHour && w.Anchor == Calendar:
			return schema.New(ErrInvalid, path+"/Anchor", "A five-hour window cannot start with a calendar day.", "Use first_use or rolling.")
		case w.Kind != Monthly && w.Anchor == Cycle:
			return schema.New(ErrInvalid, path+"/Anchor", "Only a monthly window can follow the billing cycle.", "")
		case w.LimitUSD != "" && (!decimal.MatchString(w.LimitUSD) || MicroUSD(w.LimitUSD) == 0):
			return schema.New(ErrInvalid, path+"/LimitUSD", "The limit must be a positive amount in USD at list prices.", amountHint)
		case w.TimeZone != "" && w.Anchor != Calendar:
			return schema.New(ErrInvalid, path+"/TimeZone", "Only a calendar window uses a time zone.", "")
		}
		if _, err := w.location(); err != nil {
			return schema.New(ErrInvalid, path+"/TimeZone", "This time zone is unknown.", "Use an IANA name, such as Asia/Seoul.")
		}
	}
	return nil
}

func (w Window) location() (*time.Location, error) {
	if w.TimeZone == "Local" {
		return nil, ErrInvalid // The zone of the host must not change a limit.
	}
	return time.LoadLocation(w.TimeZone)
}

// addMonths keeps the day of the month where the target month has it. A cycle
// that starts on the 31st renews on the last day of a shorter month.
func addMonths(t time.Time, months int) time.Time {
	first := time.Date(t.Year(), t.Month(), 1, t.Hour(), t.Minute(), t.Second(), t.Nanosecond(), t.Location()).AddDate(0, months, 0)
	last := first.AddDate(0, 1, -1).Day()
	return first.AddDate(0, 0, min(t.Day(), last)-1)
}

// steps returns the period of the given number of months that contains now.
// Count from the original start, so that a short month does not move the day.
func steps(start time.Time, months int, now time.Time) (from, to time.Time) {
	local := now.In(start.Location())
	n := ((local.Year()-start.Year())*12 + int(local.Month()) - int(start.Month())) / months
	for n--; !addMonths(start, (n+1)*months).After(now); n++ {
	}
	return addMonths(start, n*months), addMonths(start, (n+1)*months)
}

// Billing returns the billing cycle that contains now. It is not known without
// a start date.
func (p Plan) Billing(now time.Time) (from, to time.Time, known bool) {
	if p.CycleStart.IsZero() {
		return time.Time{}, time.Time{}, false
	}
	from, to = steps(p.CycleStart, max(1, p.CycleMonths), now)
	return from, to, true
}

// Length returns the duration of a window that has a fixed one. A monthly
// window counts 30 days when it follows the use of the account.
func (k Kind) Length() time.Duration {
	const day = 24 * time.Hour
	switch k {
	case FiveHour:
		return 5 * time.Hour
	case Daily:
		return day
	case Weekly:
		return 7 * day
	}
	return 30 * day
}

// Began returns the start of the window that ends at a time. Months, and days
// with a change of the clock, do not have a fixed length.
func (w Window) Began(end time.Time) time.Time {
	if w.Anchor == Calendar || w.Anchor == Cycle {
		if zone, err := w.location(); err == nil {
			local := end.In(zone)
			switch w.Kind {
			case Daily:
				return local.AddDate(0, 0, -1)
			case Weekly:
				return local.AddDate(0, 0, -7)
			case Monthly:
				return addMonths(local, -1)
			}
		}
	}
	return end.Add(-w.Kind.Length())
}

// Starts records the start of each window that begins with a request.
type Starts map[Kind]time.Time

// Use starts the first-use windows that ended before now. It returns the
// starts to save.
func (p Plan) Use(starts Starts, now time.Time) Starts {
	next := Starts{}
	for _, w := range p.Windows {
		if w.Anchor != FirstUse {
			continue
		}
		at, begun := starts[w.Kind]
		if !begun || !now.Before(at.Add(w.Kind.Length())) {
			at = now
		}
		next[w.Kind] = at
	}
	if len(next) == 0 {
		return nil
	}
	return next
}

// Bounds returns the window that contains now. A first-use window is not known
// before its first request, and a cycle window is not known without a start.
func (p Plan) Bounds(w Window, starts Starts, now time.Time) (from, to time.Time, known bool) {
	switch w.Anchor {
	case FirstUse:
		from = starts[w.Kind]
		to = from.Add(w.Kind.Length())
		return from, to, !from.IsZero() && now.Before(to)
	case Rolling:
		// The end of a rolling window depends on its oldest request.
		return now.Add(-w.Kind.Length()), time.Time{}, true
	case Cycle:
		if p.CycleStart.IsZero() {
			return time.Time{}, time.Time{}, false
		}
		from, to = steps(p.CycleStart, 1, now)
		return from, to, true
	}
	zone, err := w.location()
	if err != nil {
		return time.Time{}, time.Time{}, false
	}
	local := now.In(zone)
	// Construct each boundary from the date. A day with a change of the clock
	// does not have 24 hours.
	date := func(year int, month time.Month, day int) time.Time {
		return time.Date(year, month, day, 0, 0, 0, 0, zone)
	}
	year, month, day := local.Date()
	switch w.Kind {
	case Daily:
		return date(year, month, day), date(year, month, day+1), true
	case Weekly:
		monday := day - (int(local.Weekday())+6)%7
		return date(year, month, monday), date(year, month, monday+7), true
	case Monthly:
		return date(year, month, 1), date(year, month+1, 1), true
	}
	return time.Time{}, time.Time{}, false
}
