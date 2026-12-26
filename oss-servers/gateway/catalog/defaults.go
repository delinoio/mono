// SPDX-License-Identifier: Apache-2.0

package catalog

import (
	"maps"
	"net/url"
	"slices"

	"github.com/delinoio/mono/oss-servers/gateway/native"
	"github.com/delinoio/mono/oss-servers/gateway/plans"
)

// ProviderDefaults are editable suggestions for provider.set. Local is a
// routing trust decision and must be confirmed even for loopback addresses.
type ProviderDefaults struct {
	BaseURL     string
	RequiresKey bool
	Operations  []string
	// These fields are set only when the vendor's documentation requires them.
	Auth             native.AuthScheme    `json:",omitempty"`
	SessionHeader    native.SessionHeader `json:",omitempty"`
	ForwardUserAgent bool                 `json:",omitempty"`
}

// Kind tells how the vendor charges for the key of a preset.
type Kind string

const (
	// Metered keys pay for each token. Local servers also use this kind.
	Metered Kind = "metered"
	// Subscription keys draw from a plan with a fixed fee and usage limits.
	Subscription Kind = "subscription"
)

const (
	chat       = "/v1/chat/completions"
	responses  = "/v1/responses"
	embeddings = "/v1/embeddings"
	models     = "/v1/models"
	messages   = "/v1/messages"
	countInput = "/v1/messages/count_tokens"
	rerank     = "/v1/rerank"
)

type setup struct {
	kind           Kind
	baseURL, guide string
	// modelsDev is the models.dev provider whose prices measure the use of this
	// key. Leave it empty when models.dev has no such provider.
	modelsDev string
	// alternates are other documented bases of the same metered API.
	alternates []string
	// keyURL is the documented page where a person creates the key.
	keyURL string
	// service joins the presets that accept the same key. An empty value means
	// that the preset stands alone.
	service string
	// name and policy describe a preset that no source catalog lists. policy
	// links the vendor's rules for the use of the plan.
	name, policy     string
	requiresKey      bool
	operations       []string
	auth             native.AuthScheme
	session          native.SessionHeader
	forwardUserAgent bool
	// plans lists the documented tiers of a subscription. windows lists the
	// usage windows that all tiers have.
	plans   []plans.Plan
	windows []plans.Window
	// usage reads the vendor's documented usage API, which usageGuide describes.
	usage      *plans.Reporter
	usageGuide string
}

// Native dispatch appends the complete operation path to the base URL.
// Only include documented endpoints that accept the gateway's path and
// authentication scheme. Listing URLs are discovery links, never API roots.
//
// Add a subscription only when the vendor's documentation permits other tools
// than its own list. The plans of Z.AI and Alibaba Cloud do not:
// https://docs.z.ai/devpack/tool/others and
// https://www.alibabacloud.com/help/en/model-studio/more-tools.
var setups = map[string]setup{
	"anthropic": {
		kind: Metered, baseURL: "https://api.anthropic.com",
		guide:       "https://platform.claude.com/docs/en/api/overview",
		modelsDev:   "anthropic",
		keyURL:      "https://platform.claude.com/settings/keys",
		requiresKey: true,
		operations:  []string{messages, "/v1/messages/count_tokens"},
	},
	"cerebras": {
		kind: Metered, baseURL: "https://api.cerebras.ai",
		guide:       "https://inference-docs.cerebras.ai/resources/openai",
		modelsDev:   "cerebras",
		keyURL:      "https://cloud.cerebras.ai",
		requiresKey: true,
		operations:  []string{chat},
	},
	"cohere": {
		kind: Metered, baseURL: "https://api.cohere.com",
		guide:       "https://docs.cohere.com/v1/reference/rerank",
		modelsDev:   "cohere",
		keyURL:      "https://dashboard.cohere.com/api-keys",
		requiresKey: true,
		operations:  []string{rerank},
	},
	"deepseek": {
		kind: Metered, baseURL: "https://api.deepseek.com/anthropic",
		guide:       "https://api-docs.deepseek.com/guides/anthropic_api",
		modelsDev:   "deepseek",
		alternates:  []string{"https://api.deepseek.com"},
		keyURL:      "https://platform.deepseek.com/api_keys",
		requiresKey: true,
		operations:  []string{messages},
	},
	"fireworks": {
		kind: Metered, baseURL: "https://api.fireworks.ai/inference",
		guide:       "https://docs.fireworks.ai/getting-started/quickstart",
		modelsDev:   "fireworks-ai",
		keyURL:      "https://app.fireworks.ai/settings/users/api-keys",
		requiresKey: true,
		operations:  []string{chat},
	},
	"gemini": {
		kind: Metered, baseURL: "https://generativelanguage.googleapis.com",
		guide:       "https://ai.google.dev/api/generate-content",
		modelsDev:   "google",
		keyURL:      "https://aistudio.google.com/api-keys",
		requiresKey: true,
		operations:  []string{"/v1beta/models/{model}:generateContent", "/v1beta/models/{model}:streamGenerateContent", "/v1beta/models/{model}:countTokens", "/v1/models/{model}:generateContent", "/v1/models/{model}:streamGenerateContent", "/v1/models/{model}:countTokens"},
	},
	"groq": {
		kind: Metered, baseURL: "https://api.groq.com/openai",
		guide:       "https://console.groq.com/docs/api-reference",
		modelsDev:   "groq",
		keyURL:      "https://console.groq.com/keys",
		requiresKey: true,
		operations:  []string{chat, responses, models},
	},
	"huggingface": {
		kind: Metered, baseURL: "https://router.huggingface.co",
		guide:       "https://huggingface.co/docs/inference-providers/en/index",
		modelsDev:   "huggingface",
		keyURL:      "https://huggingface.co/settings/tokens",
		requiresKey: true,
		operations:  []string{chat},
	},
	"jina-ai": {
		kind: Metered, baseURL: "https://api.jina.ai",
		guide:       "https://jina.ai/embeddings/",
		keyURL:      "https://jina.ai/api-dashboard/",
		requiresKey: true,
		operations:  []string{embeddings, rerank},
	},
	"litellm": {
		kind: Metered, baseURL: "http://127.0.0.1:4000",
		guide:       "https://docs.litellm.ai/docs/proxy/quick_start",
		requiresKey: true,
		operations:  []string{chat, responses, embeddings},
	},
	"lm-studio": {
		kind: Metered, baseURL: "http://127.0.0.1:1234",
		guide:      "https://lmstudio.ai/docs/developer/openai-compat",
		operations: []string{chat, responses, embeddings, models},
	},
	"mistral": {
		kind: Metered, baseURL: "https://api.mistral.ai",
		guide:       "https://docs.mistral.ai/api/endpoint/chat",
		modelsDev:   "mistral",
		keyURL:      "https://console.mistral.ai/api-keys",
		requiresKey: true,
		operations:  []string{chat, embeddings, "/v1/ocr", models},
	},
	"moonshotai": {
		kind: Metered, baseURL: "https://api.moonshot.ai",
		guide:       "https://platform.moonshot.ai/docs/guide/start-using-kimi-api",
		modelsDev:   "moonshotai",
		keyURL:      "https://platform.kimi.ai/console/api-keys",
		requiresKey: true,
		operations:  []string{chat},
	},
	"nebius": {
		kind: Metered, baseURL: "https://api.tokenfactory.nebius.com",
		guide:       "https://docs.tokenfactory.nebius.com/quickstart",
		modelsDev:   "nebius",
		keyURL:      "https://tokenfactory.nebius.com",
		requiresKey: true,
		operations:  []string{chat},
	},
	"novita": {
		kind: Metered, baseURL: "https://api.novita.ai/openai",
		guide:       "https://novita.ai/docs/guides/llm-api",
		modelsDev:   "novita-ai",
		keyURL:      "https://novita.ai/settings/key-management",
		requiresKey: true,
		operations:  []string{chat},
	},
	"nvidia": {
		kind: Metered, baseURL: "https://integrate.api.nvidia.com",
		guide:       "https://docs.api.nvidia.com/nim/reference/llm-apis",
		modelsDev:   "nvidia",
		keyURL:      "https://build.nvidia.com/settings/api-keys",
		requiresKey: true,
		operations:  []string{chat},
	},
	"ollama": {
		kind: Metered, baseURL: "http://127.0.0.1:11434",
		guide:      "https://docs.ollama.com/openai",
		operations: []string{chat, responses, embeddings, models},
	},
	"openai": {
		kind: Metered, baseURL: "https://api.openai.com",
		guide:       "https://developers.openai.com/api/docs/quickstart/",
		modelsDev:   "openai",
		keyURL:      "https://platform.openai.com/api-keys",
		requiresKey: true,
		operations:  []string{chat, responses, embeddings, models},
	},
	"openrouter": {
		kind: Metered, baseURL: "https://openrouter.ai/api",
		guide:       "https://openrouter.ai/docs/quickstart",
		modelsDev:   "openrouter",
		keyURL:      "https://openrouter.ai/settings/keys",
		requiresKey: true,
		operations:  []string{chat, responses, embeddings, models},
	},
	"perplexity": {
		kind: Metered, baseURL: "https://api.perplexity.ai/orchestrator",
		guide:       "https://docs.perplexity.ai/docs/orchestrator/quickstart",
		modelsDev:   "perplexity-agent",
		keyURL:      "https://console.perplexity.ai/project/keys",
		requiresKey: true,
		operations:  []string{chat, responses},
	},
	"poe": {
		kind: Metered, baseURL: "https://api.poe.com",
		guide:       "https://creator.poe.com/docs/external-applications/openai-compatible-api",
		modelsDev:   "poe",
		keyURL:      "https://poe.com/api/keys",
		requiresKey: true,
		operations:  []string{chat, responses},
	},
	"sambanova": {
		kind: Metered, baseURL: "https://api.sambanova.ai",
		guide:       "https://docs.sambanova.ai/docs/en/api-reference/overview",
		modelsDev:   "sambanova",
		keyURL:      "https://cloud.sambanova.ai/apis",
		requiresKey: true,
		operations:  []string{chat, responses, embeddings, models},
	},
	"siliconflow": {
		kind: Metered, baseURL: "https://api.siliconflow.com",
		guide:       "https://docs.siliconflow.com/en/userguide/quickstart",
		modelsDev:   "siliconflow",
		keyURL:      "https://cloud.siliconflow.com/account/ak",
		requiresKey: true,
		operations:  []string{chat},
	},
	"together": {
		kind: Metered, baseURL: "https://api.together.ai",
		guide:       "https://docs.together.ai/docs/openai-api-compatibility",
		modelsDev:   "togetherai",
		alternates:  []string{"https://api.together.xyz"},
		keyURL:      "https://api.together.ai/settings/projects/~current/api-keys",
		requiresKey: true,
		operations:  []string{chat},
	},
	"venice": {
		kind: Metered, baseURL: "https://api.venice.ai/api",
		guide:       "https://docs.venice.ai/overview/getting-started",
		modelsDev:   "venice",
		keyURL:      "https://venice.ai/settings/api",
		requiresKey: true,
		operations:  []string{chat},
	},
	"vercel-ai-gateway": {
		kind: Metered, baseURL: "https://ai-gateway.vercel.sh",
		guide:       "https://vercel.com/docs/ai-gateway/openai-compat",
		modelsDev:   "vercel",
		keyURL:      "https://vercel.com/d?to=%2F%5Bteam%5D%2F%7E%2Fai-gateway%2Fapi-keys",
		requiresKey: true,
		operations:  []string{chat, models},
	},
	"vllm": {
		kind: Metered, baseURL: "http://127.0.0.1:8000",
		guide:      "https://docs.vllm.ai/en/stable/getting_started/quickstart/",
		operations: []string{chat, models},
	},
	"voyageai": {
		kind: Metered, baseURL: "https://api.voyageai.com",
		guide:       "https://docs.voyageai.com/reference/embeddings-api",
		keyURL:      "https://dashboard.voyageai.com/organization/api-keys",
		requiresKey: true,
		operations:  []string{embeddings},
	},
	"xai": {
		kind: Metered, baseURL: "https://api.grok.com",
		guide:       "https://docs.x.ai/docs/overview",
		modelsDev:   "xai",
		alternates:  []string{"https://api.x.ai"},
		keyURL:      "https://console.x.ai/team/default/api-keys",
		requiresKey: true,
		operations:  []string{responses},
	},

	// https://opencode.ai/docs/console/gateways documents the use of Go through
	// a gateway. Go requires a session ID for each conversation.
	"opencode-go": {
		kind: Subscription, baseURL: "https://opencode.ai/inference/go/openai",
		name: "OpenCode Go", service: "opencode-go",
		guide:     "https://opencode.ai/docs/console/gateways",
		policy:    "https://opencode.ai/docs/console/go#where-can-i-use-it",
		modelsDev: "opencode-go", keyURL: "https://opencode.ai/console",
		requiresKey: true, session: native.OpenCodeSession, forwardUserAgent: true,
		operations: []string{chat, responses, embeddings, models},
		plans:      openCodeGoPlans, windows: openCodeGoWindows,
		usage: &plans.OpenCodeGo, usageGuide: "https://opencode.ai/docs/console/go#usage",
	},
	"opencode-go-anthropic": {
		kind: Subscription, baseURL: "https://opencode.ai/inference/go/anthropic",
		name: "OpenCode Go (Anthropic API)", service: "opencode-go",
		guide:     "https://opencode.ai/docs/console/gateways",
		policy:    "https://opencode.ai/docs/console/go#where-can-i-use-it",
		modelsDev: "opencode-go", keyURL: "https://opencode.ai/console",
		requiresKey: true, auth: native.BearerAuth, session: native.OpenCodeSession, forwardUserAgent: true,
		operations: []string{messages},
		plans:      openCodeGoPlans, windows: openCodeGoWindows,
		usage: &plans.OpenCodeGo, usageGuide: "https://opencode.ai/docs/console/go#usage",
	},
	// The M Plan key and the pay-as-you-go key use the same base URL. The plan
	// deducts the pay-as-you-go price, so both use the list prices.
	"minimax-m-plan": {
		kind: Subscription, baseURL: "https://api.minimax.io",
		name: "MiniMax M Plan", service: "minimax-m-plan",
		guide:     "https://platform.minimax.io/docs/m-plan/other-tools",
		policy:    "https://platform.minimax.io/docs/m-plan/faq",
		modelsDev: "minimax", keyURL: "https://platform.minimax.io/console/plan",
		requiresKey: true, operations: []string{chat, responses, models},
		plans: miniMaxPlans, windows: []plans.Window{miniMaxWeekly},
		usage: &plans.MiniMaxPlan, usageGuide: "https://platform.minimax.io/docs/m-plan/usage-rules",
	},
	"minimax-m-plan-anthropic": {
		kind: Subscription, baseURL: "https://api.minimax.io/anthropic",
		name: "MiniMax M Plan (Anthropic API)", service: "minimax-m-plan",
		guide:     "https://platform.minimax.io/docs/m-plan/other-tools",
		policy:    "https://platform.minimax.io/docs/m-plan/faq",
		modelsDev: "minimax", keyURL: "https://platform.minimax.io/console/plan",
		requiresKey: true, operations: []string{messages, countInput},
		plans: miniMaxPlans, windows: []plans.Window{miniMaxWeekly},
		usage: &plans.MiniMaxPlan, usageGuide: "https://platform.minimax.io/docs/m-plan/usage-rules",
	},
	// Kimi requires the real client identity in the User-Agent.
	"kimi-code": {
		kind: Subscription, baseURL: "https://api.kimi.ai/coding",
		name:      "Kimi Code",
		guide:     "https://www.kimi.com/code/docs/en/",
		policy:    "https://www.kimi.com/code/docs/en/kimi-code/community-guidelines.html",
		modelsDev: "kimi-code-plan-global", keyURL: "https://www.kimi.ai/code/console",
		requiresKey: true, forwardUserAgent: true,
		operations: []string{chat, responses, messages, models},
		windows:    []plans.Window{{Kind: plans.FiveHour, Anchor: plans.Rolling}},
	},
	"kimi-code-cn": {
		kind: Subscription, baseURL: "https://api.kimi.com/coding",
		name:      "Kimi Code (China)",
		guide:     "https://www.kimi.com/code/docs/en/",
		policy:    "https://www.kimi.com/code/docs/en/kimi-code/community-guidelines.html",
		modelsDev: "kimi-code-plan-cn", keyURL: "https://www.kimi.com/code/console",
		requiresKey: true, forwardUserAgent: true,
		operations: []string{chat, responses, messages, models},
		windows:    []plans.Window{{Kind: plans.FiveHour, Anchor: plans.Rolling}},
	},
	"synthetic": {
		kind: Subscription, baseURL: "https://api.synthetic.new/openai",
		name: "Synthetic", service: "synthetic",
		guide:     "https://dev.synthetic.new/docs/api/overview",
		policy:    "https://synthetic.new/policies/terms-of-service",
		modelsDev: "synthetic", keyURL: "https://dev.synthetic.new/docs/api/getting-started",
		requiresKey: true, operations: []string{chat, embeddings, models},
		plans: syntheticPlans,
	},
	"synthetic-anthropic": {
		kind: Subscription, baseURL: "https://api.synthetic.new/anthropic",
		name: "Synthetic (Anthropic API)", service: "synthetic",
		guide:     "https://dev.synthetic.new/docs/api/overview",
		policy:    "https://synthetic.new/policies/terms-of-service",
		modelsDev: "synthetic", keyURL: "https://dev.synthetic.new/docs/api/getting-started",
		requiresKey: true, auth: native.BearerAuth, operations: []string{messages, countInput},
		plans: syntheticPlans,
	},
	// The plan converts its use from the prices of the open platform.
	"stepfun-step-plan": {
		kind: Subscription, baseURL: "https://api.stepfun.ai/step_plan",
		name:      "StepFun Step Plan",
		guide:     "https://platform.stepfun.ai/docs/en/step-plan/integrations/reasoning-api",
		policy:    "https://platform.stepfun.ai/docs/en/step-plan/overview",
		modelsDev: "stepfun-ai", keyURL: "https://platform.stepfun.ai/interface-key",
		requiresKey: true, auth: native.BearerAuth, operations: []string{chat, messages},
		plans: stepFunPlans, windows: monthlyCycle,
	},
	"ollama-cloud": {
		kind: Subscription, baseURL: "https://ollama.com",
		name:      "Ollama Cloud",
		guide:     "https://docs.ollama.com/api/openai-compatibility",
		policy:    "https://ollama.com/terms",
		modelsDev: "ollama-cloud", keyURL: "https://ollama.com/settings/keys",
		requiresKey: true, auth: native.BearerAuth, operations: []string{chat, responses, messages, models},
	},
}

// Origins returns the HTTPS origin of every curated remote preset, for a
// server that approves provider endpoints. Loopback presets have no entry.
func Origins() []string {
	seen := map[string]bool{}
	for _, s := range setups {
		if u, err := url.Parse(s.baseURL); err == nil && u.Scheme == "https" {
			seen["https://"+u.Host] = true
		}
	}
	return slices.Sorted(maps.Keys(seen))
}
