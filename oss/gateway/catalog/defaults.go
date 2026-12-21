// SPDX-License-Identifier: Apache-2.0

package catalog

// ProviderDefaults are editable suggestions for provider.set. Local is a
// routing trust decision and must be confirmed even for loopback addresses.
type ProviderDefaults struct {
	BaseURL     string
	RequiresKey bool
	Operations  []string
}

const (
	chat       = "/v1/chat/completions"
	responses  = "/v1/responses"
	embeddings = "/v1/embeddings"
	models     = "/v1/models"
	messages   = "/v1/messages"
	rerank     = "/v1/rerank"
)

// Native dispatch appends the complete operation path to the base URL.
// Only include documented endpoints that accept the gateway's path and
// authentication scheme. Listing URLs are discovery links, never API roots.
var setups = map[string]struct {
	baseURL, guide string
	requiresKey    bool
	operations     []string
}{
	"anthropic": {"https://api.anthropic.com", "https://platform.claude.com/docs/en/api/overview", true, []string{messages, "/v1/messages/count_tokens"}},
	"cerebras":  {"https://api.cerebras.ai", "https://inference-docs.cerebras.ai/resources/openai", true, []string{chat}},
	"cohere":    {"https://api.cohere.com", "https://docs.cohere.com/v1/reference/rerank", true, []string{rerank}},
	"deepseek":  {"https://api.deepseek.com/anthropic", "https://api-docs.deepseek.com/guides/anthropic_api", true, []string{messages}},
	"fireworks": {"https://api.fireworks.ai/inference", "https://docs.fireworks.ai/getting-started/quickstart", true, []string{chat}},
	"gemini": {"https://generativelanguage.googleapis.com", "https://ai.google.dev/api/generate-content", true, []string{
		"/v1beta/models/{model}:generateContent", "/v1beta/models/{model}:streamGenerateContent", "/v1beta/models/{model}:countTokens",
		"/v1/models/{model}:generateContent", "/v1/models/{model}:streamGenerateContent", "/v1/models/{model}:countTokens",
	}},
	"groq":              {"https://api.groq.com/openai", "https://console.groq.com/docs/api-reference", true, []string{chat, responses, models}},
	"huggingface":       {"https://router.huggingface.co", "https://huggingface.co/docs/inference-providers/en/index", true, []string{chat}},
	"jina-ai":           {"https://api.jina.ai", "https://jina.ai/embeddings/", true, []string{embeddings, rerank}},
	"litellm":           {"http://127.0.0.1:4000", "https://docs.litellm.ai/docs/proxy/quick_start", true, []string{chat, responses, embeddings}},
	"lm-studio":         {"http://127.0.0.1:1234", "https://lmstudio.ai/docs/developer/openai-compat", false, []string{chat, responses, embeddings, models}},
	"mistral":           {"https://api.mistral.ai", "https://docs.mistral.ai/api/endpoint/chat", true, []string{chat, embeddings, "/v1/ocr", models}},
	"moonshotai":        {"https://api.moonshot.ai", "https://platform.moonshot.ai/docs/guide/start-using-kimi-api", true, []string{chat}},
	"nebius":            {"https://api.tokenfactory.nebius.com", "https://docs.tokenfactory.nebius.com/quickstart", true, []string{chat}},
	"novita":            {"https://api.novita.ai/openai", "https://novita.ai/docs/guides/llm-api", true, []string{chat}},
	"nvidia":            {"https://integrate.api.nvidia.com", "https://docs.api.nvidia.com/nim/reference/llm-apis", true, []string{chat}},
	"ollama":            {"http://127.0.0.1:11434", "https://docs.ollama.com/openai", false, []string{chat, responses, embeddings, models}},
	"openai":            {"https://api.openai.com", "https://developers.openai.com/api/docs/quickstart/", true, []string{chat, responses, embeddings, models}},
	"openrouter":        {"https://openrouter.ai/api", "https://openrouter.ai/docs/quickstart", true, []string{chat, responses, embeddings, models}},
	"perplexity":        {"https://api.perplexity.ai/orchestrator", "https://docs.perplexity.ai/docs/orchestrator/quickstart", true, []string{chat, responses}},
	"poe":               {"https://api.poe.com", "https://creator.poe.com/docs/external-applications/openai-compatible-api", true, []string{chat, responses}},
	"sambanova":         {"https://api.sambanova.ai", "https://docs.sambanova.ai/docs/en/api-reference/overview", true, []string{chat, responses, embeddings, models}},
	"siliconflow":       {"https://api.siliconflow.com", "https://docs.siliconflow.com/en/userguide/quickstart", true, []string{chat}},
	"together":          {"https://api.together.ai", "https://docs.together.ai/docs/openai-api-compatibility", true, []string{chat}},
	"venice":            {"https://api.venice.ai/api", "https://docs.venice.ai/overview/getting-started", true, []string{chat}},
	"vercel-ai-gateway": {"https://ai-gateway.vercel.sh", "https://vercel.com/docs/ai-gateway/openai-compat", true, []string{chat, models}},
	"vllm":              {"http://127.0.0.1:8000", "https://docs.vllm.ai/en/stable/getting_started/quickstart/", false, []string{chat, models}},
	"voyageai":          {"https://api.voyageai.com", "https://docs.voyageai.com/reference/embeddings-api", true, []string{embeddings}},
	"xai":               {"https://api.grok.com", "https://docs.x.ai/docs/overview", true, []string{responses}},
}
