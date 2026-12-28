// SPDX-License-Identifier: Apache-2.0

package gateway

import (
	"context"
	"errors"
	"log/slog"
	"maps"
	"slices"
	"sync"
	"time"

	"github.com/delinoio/mono/oss-servers/gateway/catalog"
	"github.com/delinoio/mono/oss-servers/gateway/secrets"
	"github.com/delinoio/mono/oss-servers/gateway/store"
)

const (
	referenceDocument = "models.dev"
	modelsDevOff      = "off"
)

// referenceData is this replica's copy of the shared models.dev catalog.
type referenceData struct {
	mu       sync.RWMutex
	current  *catalog.Reference
	document store.Document // without its payload
}

func (d *referenceData) get() *catalog.Reference {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return d.current
}

// modelsDevSource reads MODELS_DEV_URL. An empty value selects the public
// catalog, and "off" stops all downloads. The embedded snapshot stays in use.
func modelsDevSource(value string) (string, error) {
	switch {
	case value == "":
		return catalog.ModelsDevURL, nil
	case value == modelsDevOff:
		return "", nil
	case catalog.ValidSource(value):
		return value, nil
	}
	return "", errors.New("invalid MODELS_DEV_URL")
}

func (g *gateway) configureModelsDev(value string) (err error) {
	g.modelsDev, err = modelsDevSource(value)
	return err
}

func modelsDevMappings(cfg settings) map[string]catalog.Mapping {
	out := map[string]catalog.Mapping{}
	for name, p := range cfg.Providers {
		if p.Mock {
			continue
		}
		if m, ok := catalog.MapBaseURL(p.BaseURL); ok {
			out[name] = m
		}
	}
	return out
}

// attachCatalog connects the shared models.dev data to a loaded state. It
// performs no I/O and is safe inside a transaction.
func (g *gateway) attachCatalog(s *state) {
	s.Catalog.Attach(g.reference.get(), func(ws string) map[string]catalog.Mapping {
		if sp := s.Spaces[ws]; sp != nil {
			return modelsDevMappings(sp.Config)
		}
		return nil
	})
}

// adoptModels gives the current models.dev facts to the models of a workspace's
// routes and to the models that an operator edited. Run it in the transaction
// that changes a route, so that the next request sees its price. The
// maintenance worker covers all other changes.
func (g *gateway) adoptModels(s *state, ws string) {
	sp := s.Spaces[ws]
	if sp == nil || g.reference.get() == nil {
		return
	}
	g.attachCatalog(s)
	changed := s.Catalog.Reconcile(ws, time.Now().UTC())
	changed = s.Catalog.AdoptStored(ws) || changed
	for _, a := range sp.Config.Aliases {
		for _, r := range a.Routes {
			if r.Pool != "" {
				changed = s.adoptPoolModel(ws, sp, r) || changed
				continue
			}
			if !sp.Config.Providers[r.Provider].Mock {
				changed = s.Catalog.Adopt(ws, r.Provider, r.Model) || changed
			}
		}
	}
	if changed {
		s.Privacy.Invalidate(ws)
	}
}

// loadReference replaces this replica's copy when another one saved new data.
func (g *gateway) loadReference(ctx context.Context) error {
	g.reference.mu.RLock()
	known := g.reference.document.Version
	g.reference.mu.RUnlock()
	doc, found, err := g.db.LoadDocument(ctx, referenceDocument, known)
	if err != nil || !found {
		return err
	}
	stored, err := catalog.DecodeReference(doc.Payload)
	if err != nil {
		return err
	}
	g.useReference(doc, stored)
	return nil
}

func (g *gateway) useReference(doc store.Document, stored *catalog.Reference) {
	doc.Payload = nil
	g.reference.mu.Lock()
	defer g.reference.mu.Unlock()
	// A new release can embed a newer snapshot than an offline installation has.
	g.reference.current = catalog.Newest(stored, g.reference.current)
	g.reference.document = doc
}

// syncReference downloads models.dev at most once a day per installation. The
// claim commits before the request, and no transaction is open during the I/O.
func (g *gateway) syncReference(ctx context.Context) error {
	if err := g.loadReference(ctx); err != nil {
		return err
	}
	if g.modelsDev == "" {
		return nil
	}
	now := time.Now().UTC()
	due := false
	if err := g.db.View(ctx, func(s *state) error { due = s.Catalog.Download.Due(now); return nil }); err != nil || !due {
		return err
	}
	if err := g.db.Update(ctx, func(s *state) error { due = s.Catalog.Download.Claim(now); return nil }); err != nil || !due {
		return err
	}
	g.reference.mu.RLock()
	last, doc := g.reference.current, g.reference.document
	g.reference.mu.RUnlock()
	tag := doc.Tag
	if doc.Source != g.modelsDev {
		// An entity tag has a meaning only at the source that issued it.
		tag = ""
	}
	raw, next, err := catalog.DownloadReference(ctx, g.client, g.modelsDev, tag)
	finished := time.Now().UTC()
	var reference *catalog.Reference
	switch {
	case errors.Is(err, catalog.ErrNotModified):
		reference = last.Refreshed(finished)
	case err == nil:
		reference, err = catalog.ParseReference(raw, last, finished)
	}
	if reference == nil || err != nil && !errors.Is(err, catalog.ErrNotModified) {
		// Keep the last good data. The claim already scheduled the retry.
		slog.WarnContext(ctx, "models.dev catalog kept", "reason", err)
		return nil
	}
	payload, err := reference.Encode()
	if err != nil {
		return err
	}
	saved := store.Document{Version: newID(), Source: g.modelsDev, Tag: next, Payload: payload}
	if err := g.db.SaveDocument(ctx, referenceDocument, saved); err != nil {
		return err
	}
	g.useReference(saved, reference)
	slog.InfoContext(ctx, "models.dev catalog refreshed", "providers", len(reference.Providers))
	return g.db.Update(ctx, func(s *state) error {
		s.Catalog.Download.Finish(now, finished)
		for ws := range s.Spaces {
			g.adoptModels(s, ws)
		}
		return nil
	})
}

type modelSync struct {
	workspace, provider, key string
	target                   provider
	credential               credential
	attempt                  time.Time
}

// dueModelSync finds a provider whose own model index needs a refresh. Only a
// provider that explicitly allows /v1/models takes part.
func (g *gateway) dueModelSync(s *state, now time.Time) (modelSync, bool) {
	if g.cloud != nil && !g.cloud.Allowed(&s.Hybrid, now) {
		return modelSync{}, false
	}
	var selected modelSync
	var oldest time.Time
	found := false
	for _, ws := range slices.Sorted(maps.Keys(s.Spaces)) {
		sp := s.Spaces[ws]
		for _, name := range slices.Sorted(maps.Keys(sp.Config.Providers)) {
			p := sp.Config.Providers[name]
			if p.Mock || !slices.Contains(p.Operations, "/v1/models") {
				continue
			}
			job := modelSync{workspace: ws, provider: name, target: p}
			// Prefer the most recent key. A new key can repair a failed index.
			for _, key := range slices.Sorted(maps.Keys(sp.Credentials)) {
				c := sp.Credentials[key]
				if c.serves(name) && s.backgroundCredential(ws, c) && c.Revision > job.credential.Revision {
					job.key, job.credential = key, c
				}
			}
			if p.RequiresKey && job.key == "" {
				continue
			}
			schedule := s.Catalog.Schedules[ws][name]
			if schedule.Revision == job.credential.Revision && !schedule.Due(now) {
				continue
			}
			// The oldest attempt goes first, so that one slow provider cannot
			// delay the others for ever.
			if !found || schedule.LastAttempt.Before(oldest) {
				selected, oldest, found = job, schedule.LastAttempt, true
			}
		}
	}
	return selected, found
}

func (s *state) claimModelSync(job *modelSync, now time.Time) {
	c := &s.Catalog
	if c.Schedules == nil {
		c.Schedules = map[string]map[string]catalog.Schedule{}
	}
	if c.Schedules[job.workspace] == nil {
		c.Schedules[job.workspace] = map[string]catalog.Schedule{}
	}
	schedule := c.Schedules[job.workspace][job.provider]
	if schedule.Revision != job.credential.Revision {
		schedule = catalog.Schedule{Revision: job.credential.Revision}
	}
	schedule.Claim(now)
	c.Schedules[job.workspace][job.provider] = schedule
	job.attempt = now
}

// syncProviderModels refreshes one provider index per call. A failure keeps the
// last good index and does not make it stale: a scheduled request must not stop
// a route that worked before it.
// The first result reports whether another provider can be due.
func (g *gateway) syncProviderModels(ctx context.Context) (bool, error) {
	now := time.Now().UTC()
	var job modelSync
	due := false
	if err := g.db.View(ctx, func(s *state) error { _, due = g.dueModelSync(s, now); return nil }); err != nil || !due {
		return false, err
	}
	if err := g.db.Update(ctx, func(s *state) error {
		if job, due = g.dueModelSync(s, now); due {
			s.claimModelSync(&job, now)
		}
		return nil
	}); err != nil || !due {
		return false, err
	}
	var token string
	var refreshErr error
	if job.key != "" {
		token, refreshErr = secrets.Resolve(ctx, g.key, job.workspace, job.key, job.target.BaseURL, job.credential.Value)
	}
	resolved := time.Now().UTC()
	var updates []catalog.Update
	if refreshErr == nil {
		// A secret lookup can outlast the grant, the registration or the policy
		// lease of a Hybrid installation.
		if err := g.db.View(ctx, func(s *state) error {
			if !job.current(s) || g.cloud != nil && !g.cloud.Allowed(&s.Hybrid, time.Now()) {
				return errDenied
			}
			return nil
		}); err != nil {
			return true, nil
		}
		updates, _ = catalog.Fetch(ctx, g.client, job.target.BaseURL, token)
	}
	return true, g.db.Update(ctx, func(s *state) error {
		if !job.current(s) {
			return nil
		}
		finished := time.Now().UTC()
		if job.key != "" {
			sp := s.Spaces[job.workspace]
			c := sp.Credentials[job.key]
			c.Status.Record(resolved, refreshErr)
			sp.Credentials[job.key] = c
		}
		outcome := "unavailable"
		inv := s.Catalog.Workspaces[job.workspace][job.provider]
		// Sync marks the index as failed when it rejects the data. Check the
		// data first, so that a bad answer changes nothing.
		if len(updates) > 0 && catalog.ValidIndex(updates) && (inv == nil || !inv.Status.LastAttempt.After(resolved)) {
			g.attachCatalog(s)
			if s.Catalog.Sync(job.workspace, job.provider, updates, finished) == nil {
				outcome = "success"
				s.recordModelList(job.workspace, job.key, finished)
				schedule := s.Catalog.Schedules[job.workspace][job.provider]
				schedule.Finish(job.attempt, finished)
				s.Catalog.Schedules[job.workspace][job.provider] = schedule
				g.adoptModels(s, job.workspace)
				s.Privacy.Invalidate(job.workspace)
			}
		}
		s.Audit = append(s.Audit, audit{At: finished, ID: newID(), Workspace: job.workspace, Actor: "scheduler", Action: "model.sync", Target: job.workspace, Outcome: outcome})
		slog.InfoContext(ctx, "scheduled model sync finished", "workspace", job.workspace, "outcome", outcome, "models", len(updates))
		return nil
	})
}

// recordModelList notes that the provider accepted a key. The caller checked in
// the same transaction that the key did not change since the request.
func (s *state) recordModelList(ws, key string, at time.Time) {
	if c, ok := s.space(ws).Credentials[key]; ok {
		c.Usage.ModelListAt = at.UTC()
		s.space(ws).Credentials[key] = c
	}
}

func (j modelSync) current(s *state) bool {
	// Resetting a provider drops its claim even if the name and URL have been
	// reused by the time the request completes.
	schedule := s.Catalog.Schedules[j.workspace][j.provider]
	if !schedule.LastAttempt.Equal(j.attempt) {
		return false
	}
	sp := s.Spaces[j.workspace]
	if sp == nil {
		return false
	}
	p, ok := sp.Config.Providers[j.provider]
	if !ok || p.BaseURL != j.target.BaseURL || !slices.Contains(p.Operations, "/v1/models") {
		return false
	}
	c, ok := sp.Credentials[j.key]
	return j.key == "" && !p.RequiresKey || ok && s.backgroundCredential(j.workspace, c) && c.Revision == j.credential.Revision
}

// pruneSchedules forgets the providers that a workspace removed.
func (s *state) pruneSchedules() {
	for ws, schedules := range s.Catalog.Schedules {
		for name := range schedules {
			if sp := s.Spaces[ws]; sp == nil || sp.Config.Providers[name].Name == "" {
				delete(schedules, name)
			}
		}
	}
}

// every limits a serial worker that polls the shared state. The worker runs
// again on the next tick while it reports more work.
func every(interval time.Duration, work func(context.Context) (bool, error)) func(context.Context) error {
	var next time.Time
	return func(ctx context.Context) error {
		if time.Now().Before(next) {
			return nil
		}
		more, err := work(ctx)
		if !more || err != nil {
			next = time.Now().Add(interval)
		}
		return err
	}
}
