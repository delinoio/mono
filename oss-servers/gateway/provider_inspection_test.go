// SPDX-License-Identifier: Apache-2.0

package gateway

import (
	"net/http"
	"testing"
	"time"

	"github.com/delinoio/mono/oss-servers/gateway/routing"
)

func TestProviderInspection(t *testing.T) {
	t.Parallel()
	now := time.Unix(1000, 0)
	var s state
	sp := s.space("w")
	sp.Config.Providers = map[string]provider{"p": {Name: "p"}}
	sp.Config.Aliases = map[string]alias{"alias": {Routes: []route{{Provider: "p", Model: "m"}, {Provider: "p", Model: "new"}}}}
	for _, id := range []string{"one", "two"} {
		sp.Credentials[id] = credential{Name: id, Provider: "p", Account: "acct", QuotaGroup: "q"}
	}
	c := routing.Candidate{Namespace: "w", Provider: "p", Account: "p/acct", Key: "one", QuotaGroup: "q", Model: "m"}
	s.Routing.UpdateQuota(c, http.Header{"X-Ratelimit-Remaining-Requests": {"0"}, "X-Ratelimit-Reset-Requests": {"1m"}}, now)
	for _, outcome := range []routing.Outcome{routing.Success, routing.Timeout, routing.Throttled} {
		s.Routing.Observe(c, outcome, 5*time.Millisecond, now, routing.HealthConfig{Failures: 1})
	}
	keys := settingsCall(t, &s, "w", "credential.list", nil, true).([]keyInfo)
	if len(keys) != 2 || keys[0].CooldownUntil == nil || keys[1].CooldownUntil != nil {
		t.Fatal(keys)
	}
	for _, k := range keys {
		if k.Quota.Requests == nil || *k.Quota.Requests != 0 || k.Quota.Tokens != nil {
			t.Fatal(k)
		}
	}
	for _, k := range []keyInfo{s.keyInfo("other", sp.Credentials["one"], now), s.keyInfo("w", sp.Credentials["one"], now.Add(time.Minute))} {
		if k.Quota.Requests != nil || k.CooldownUntil != nil {
			t.Fatal("expired or foreign quota", k)
		}
	}
	models := settingsCall(t, &s, "w", "provider.list", nil, true).([]providerInfo)[0].Models
	if h := models["m"]; h.Status != "unhealthy" || h.Attempts != 2 || h.Timeouts != 1 || h.Errors != 1 || *h.MeanLatencyMS != 5 || *h.SuccessRate != 0.5 {
		t.Fatal(h)
	}
	if models["new"].SuccessRate != nil || s.providerInfo("other", sp.Config, now)[0].Models["m"].Status != "unknown" || s.providerInfo("w", sp.Config, now.Add(2*time.Hour))[0].Models["m"].Status != "stale" {
		t.Fatal("incorrect freshness")
	}
}
