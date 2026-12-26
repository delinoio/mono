// SPDX-License-Identifier: Apache-2.0

package catalog

import (
	"bufio"
	"bytes"
	"cmp"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"math/big"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/delinoio/mono/oss-servers/gateway/metering"
)

// Reference is a compact copy of the models.dev data of the curated presets.
// It is public data for an installation, not workspace state. Never store it in
// the encrypted state row. A Reference is immutable after its construction.
type Reference struct {
	Providers map[string]Section
}

// Section is the last good data of one models.dev provider.
type Section struct {
	RefreshedAt time.Time
	Models      map[string]Update
}

//go:embed modelsdev.jsonl
var embeddedReference []byte

// EmbeddedReference returns the reviewed snapshot of this release.
var EmbeddedReference = sync.OnceValue(func() *Reference {
	r, err := DecodeReference(embeddedReference)
	if err != nil {
		panic("invalid embedded models.dev snapshot")
	}
	return r
})

// ErrReference reports data that must not replace the last good data. Errors
// that wrap it name only fields of the public catalog.
var ErrReference = errors.New("invalid models.dev catalog")

// MaxReferenceBytes bounds the uncompressed catalog, which has about 7.5 MB.
const MaxReferenceBytes = 32 << 20

const (
	maxReferenceModels = 5000 // per provider
	maxPerMillion      = 1_000_000
)

func referenceIDs() []string {
	seen := map[string]bool{}
	for _, s := range setups {
		if s.modelsDev != "" {
			seen[s.modelsDev] = true
		}
	}
	return slices.Sorted(maps.Keys(seen))
}

// These are the documented fields of https://models.dev/api.json that the
// gateway uses. Prices are USD per million tokens.
type sourceCost struct {
	Input     json.Number `json:"input"`
	Output    json.Number `json:"output"`
	CacheRead json.Number `json:"cache_read"`
	Write     json.Number `json:"cache_write"`
}

type sourceModel struct {
	ID         string `json:"id"`
	Type       string `json:"type"`
	Status     string `json:"status"`
	Reasoning  bool   `json:"reasoning"`
	Tools      bool   `json:"tool_call"`
	Structured bool   `json:"structured_output"`
	Modalities struct {
		Input  []string `json:"input"`
		Output []string `json:"output"`
	} `json:"modalities"`
	Limit struct {
		Context int64 `json:"context"`
	} `json:"limit"`
	Cost *struct {
		sourceCost
		Tiers []struct {
			sourceCost
			Tier struct {
				Type string `json:"type"`
				Size int64  `json:"size"`
			} `json:"tier"`
		} `json:"tiers"`
	} `json:"cost"`
}

var number = regexp.MustCompile(`^[0-9]{1,9}(\.[0-9]{1,16})?([eE][-+]?[0-9]{1,2})?$`)

// perToken converts USD per million tokens to the exact decimal USD per token.
func perToken(n json.Number) (string, error) {
	if n == "" {
		return "", nil
	}
	value, ok := new(big.Rat), number.MatchString(n.String())
	if ok {
		value, ok = value.SetString(n.String())
	}
	if !ok || value.Cmp(big.NewRat(maxPerMillion, 1)) > 0 {
		return "", ErrReference
	}
	value.Quo(value, big.NewRat(1_000_000, 1))
	digits, exact := value.FloatPrec()
	s := value.FloatString(digits)
	if !exact || !decimal.MatchString(s) {
		return "", ErrReference
	}
	return s, nil
}

func (c sourceCost) rates() (Rates, error) {
	var r Rates
	for _, f := range []struct {
		to   *string
		from json.Number
	}{{&r.InputUSD, c.Input}, {&r.OutputUSD, c.Output}, {&r.CachedUSD, c.CacheRead}, {&r.CacheWriteUSD, c.Write}} {
		var err error
		if *f.to, err = perToken(f.from); err != nil {
			return Rates{}, err
		}
	}
	return r, nil
}

// update converts one model. The second result is false for a model that the
// gateway cannot price by token, such as an image or speech model.
func (m sourceModel) update() (Update, bool, error) {
	if m.Type != "" && m.Type != "chat" && m.Type != "embedding" {
		return Update{}, false, nil
	}
	u := Update{ID: m.ID, Context: m.Limit.Context, Features: []string{}, Deprecated: m.Status == "deprecated"}
	if m.Type != "embedding" && slices.Contains(m.Modalities.Output, "text") {
		// models.dev has no streaming field. It lists models for the AI SDK,
		// and the native text APIs of every curated preset stream.
		u.Features = append(u.Features, "streaming")
	}
	for _, f := range []struct {
		name string
		has  bool
	}{{"tools", m.Tools}, {"structured_outputs", m.Structured}, {"reasoning", m.Reasoning}, {"images", slices.Contains(m.Modalities.Input, "image")}} {
		if f.has {
			u.Features = append(u.Features, f.name)
		}
	}
	if m.Cost != nil {
		rates, err := m.Cost.rates()
		if err != nil {
			return Update{}, false, err
		}
		representable := true
		for _, t := range m.Cost.Tiers {
			tier, err := t.rates()
			if err != nil {
				return Update{}, false, err
			}
			// Do not guess a price that depends on another condition.
			representable = representable && t.Tier.Type == "context"
			rates.Tiers = append(rates.Tiers, metering.PriceTier{AboveInput: t.Tier.Size, InputUSD: tier.InputUSD, OutputUSD: tier.OutputUSD, CachedUSD: tier.CachedUSD, CacheWriteUSD: tier.CacheWriteUSD})
		}
		slices.SortFunc(rates.Tiers, func(a, b metering.PriceTier) int { return cmp.Compare(a.AboveInput, b.AboveInput) })
		if representable {
			u.InputUSD, u.OutputUSD, u.CachedUSD, u.CacheWriteUSD, u.Tiers = rates.InputUSD, rates.OutputUSD, rates.CachedUSD, rates.CacheWriteUSD, rates.Tiers
		}
	}
	if u.validate() != nil {
		return Update{}, false, ErrReference
	}
	return u, true, nil
}

// ParseReference reads the public models.dev catalog and keeps the providers of
// the curated presets. It rejects the complete document when a used field has
// an unexpected type or value. A provider that the document omits keeps its
// section from the last good data.
func ParseReference(raw []byte, last *Reference, now time.Time) (*Reference, error) {
	if len(raw) > MaxReferenceBytes {
		return nil, fmt.Errorf("%w: too large", ErrReference)
	}
	var source map[string]json.RawMessage
	if json.Unmarshal(raw, &source) != nil {
		return nil, fmt.Errorf("%w: not an object of providers", ErrReference)
	}
	out := &Reference{Providers: map[string]Section{}}
	ids := referenceIDs()
	for _, id := range ids {
		if source[id] == nil {
			continue
		}
		var provider struct {
			ID     string                 `json:"id"`
			Models map[string]sourceModel `json:"models"`
		}
		if json.Unmarshal(source[id], &provider) != nil || provider.ID != id || len(provider.Models) == 0 || len(provider.Models) > maxReferenceModels {
			return nil, fmt.Errorf("%w: provider %s", ErrReference, id)
		}
		section := Section{RefreshedAt: now.UTC(), Models: map[string]Update{}}
		for key, m := range provider.Models {
			u, ok, err := m.update()
			if err != nil || key != m.ID {
				return nil, fmt.Errorf("%w: model of provider %s", ErrReference, id)
			}
			if ok {
				section.Models[key] = u
			}
		}
		out.Providers[id] = section
	}
	// Most curated providers are missing only when the document is not the
	// catalog, or when it is incomplete.
	if len(out.Providers)*2 < len(ids) {
		return nil, fmt.Errorf("%w: %d of %d providers", ErrReference, len(out.Providers), len(ids))
	}
	return Newest(out, last), nil
}

// Newest combines references. Each provider keeps its most recent section.
func Newest(refs ...*Reference) *Reference {
	out := &Reference{Providers: map[string]Section{}}
	for _, r := range refs {
		if r == nil {
			continue
		}
		for id, section := range r.Providers {
			if current, ok := out.Providers[id]; !ok || section.RefreshedAt.After(current.RefreshedAt) {
				out.Providers[id] = section
			}
		}
	}
	return out
}

// Refreshed returns the same facts with a new check time, after the source
// reported that it has no newer data. Only the providers of the last download
// were checked. A section that an earlier download left behind keeps its time.
func (r *Reference) Refreshed(now time.Time) *Reference {
	var last time.Time
	for _, section := range r.Providers {
		if section.RefreshedAt.After(last) {
			last = section.RefreshedAt
		}
	}
	out := &Reference{Providers: map[string]Section{}}
	for id, section := range r.Providers {
		if section.RefreshedAt.Equal(last) {
			section.RefreshedAt = now.UTC()
		}
		out.Providers[id] = section
	}
	return out
}

// The stored form has one line per model, so that a person can review the
// difference between two snapshots. A provider line precedes its models.
type referenceLine struct {
	Provider    string               `json:",omitempty"`
	RefreshedAt *time.Time           `json:",omitempty"`
	ID          string               `json:",omitempty"`
	Context     int64                `json:",omitempty"`
	Features    []string             `json:",omitempty"`
	Deprecated  bool                 `json:",omitempty"`
	InputUSD    string               `json:",omitempty"`
	OutputUSD   string               `json:",omitempty"`
	CachedUSD   string               `json:",omitempty"`
	CacheWrite  string               `json:"CacheWriteUSD,omitempty"`
	Tiers       []metering.PriceTier `json:",omitempty"`
}

func (r *Reference) Encode() ([]byte, error) {
	var out bytes.Buffer
	enc := json.NewEncoder(&out)
	enc.SetEscapeHTML(false)
	for _, id := range slices.Sorted(maps.Keys(r.Providers)) {
		section := r.Providers[id]
		if err := enc.Encode(referenceLine{Provider: id, RefreshedAt: &section.RefreshedAt}); err != nil {
			return nil, err
		}
		for _, model := range slices.Sorted(maps.Keys(section.Models)) {
			u := section.Models[model]
			if err := enc.Encode(referenceLine{ID: u.ID, Context: u.Context, Features: u.Features, Deprecated: u.Deprecated, InputUSD: u.InputUSD, OutputUSD: u.OutputUSD, CachedUSD: u.CachedUSD, CacheWrite: u.CacheWriteUSD, Tiers: u.Tiers}); err != nil {
				return nil, err
			}
		}
	}
	return out.Bytes(), nil
}

func DecodeReference(raw []byte) (*Reference, error) {
	out := &Reference{Providers: map[string]Section{}}
	lines := bufio.NewReader(bytes.NewReader(raw))
	provider := ""
	for {
		line, err := lines.ReadBytes('\n')
		if errors.Is(err, io.EOF) && len(line) == 0 {
			break
		}
		if err != nil {
			return nil, ErrReference
		}
		var entry referenceLine
		dec := json.NewDecoder(bytes.NewReader(line))
		dec.DisallowUnknownFields()
		if dec.Decode(&entry) != nil {
			return nil, ErrReference
		}
		if entry.Provider != "" {
			provider = entry.Provider
			if _, seen := out.Providers[provider]; seen || entry.RefreshedAt == nil {
				return nil, ErrReference
			}
			out.Providers[provider] = Section{*entry.RefreshedAt, map[string]Update{}}
			continue
		}
		u := Update{ID: entry.ID, Context: entry.Context, Features: entry.Features, Deprecated: entry.Deprecated, InputUSD: entry.InputUSD, OutputUSD: entry.OutputUSD, CachedUSD: entry.CachedUSD, CacheWriteUSD: entry.CacheWrite, Tiers: entry.Tiers}
		if u.Features == nil {
			u.Features = []string{}
		}
		section, ok := out.Providers[provider]
		if !ok || u.validate() != nil {
			return nil, ErrReference
		}
		section.Models[u.ID] = u
	}
	if len(out.Providers) == 0 {
		return nil, ErrReference
	}
	return out, nil
}

// Mapping names the models.dev provider of a registered provider.
type Mapping struct {
	ModelsDevID string
	Kind        Kind
}

func normalBase(s string) string {
	return strings.TrimSuffix(strings.TrimRight(s, "/"), "/v1")
}

var mappedBases = sync.OnceValue(func() map[string]Mapping {
	out := map[string]Mapping{}
	for _, s := range setups {
		if s.modelsDev != "" {
			for _, base := range append(slices.Clone(s.alternates), s.baseURL) {
				out[normalBase(base)] = Mapping{s.modelsDev, s.kind}
			}
		}
	}
	return out
})

// MapBaseURL finds the curated preset that owns a base URL. The name that a
// person gave the provider never selects a price list.
func MapBaseURL(baseURL string) (Mapping, bool) {
	m, ok := mappedBases()[normalBase(baseURL)]
	return m, ok
}
