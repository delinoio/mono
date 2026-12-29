// SPDX-License-Identifier: Apache-2.0

package gateway

import (
	"reflect"

	"github.com/delinoio/mono/oss-servers/gateway/catalog"
	"github.com/delinoio/mono/oss-servers/gateway/config"
	"github.com/delinoio/mono/oss-servers/gateway/guard"
	"github.com/delinoio/mono/oss-servers/gateway/identity"
	"github.com/delinoio/mono/oss-servers/gateway/keys"
	"github.com/delinoio/mono/oss-servers/gateway/ledger"
	"github.com/delinoio/mono/oss-servers/gateway/metering"
	"github.com/delinoio/mono/oss-servers/gateway/monitor"
	"github.com/delinoio/mono/oss-servers/gateway/plans"
	"github.com/delinoio/mono/oss-servers/gateway/routing"
	"github.com/delinoio/mono/oss-servers/gateway/schema"
)

// actionDoc documents one management action for action.describe. The name and
// the grant come from management.proto. To add an action, add one entry to
// actionDocs. The tests report a missing or incorrect entry.
type actionDoc struct {
	Description string
	// Input is a zero value of the type that the handler decodes. Nil means
	// that the action takes no input.
	Input any
	// Fields limits an Input type that serves several actions. Nil selects all.
	Fields []string
	// Required fields must be present and must not be empty.
	Required []string
	// Help replaces the description of a field that means more in this action.
	Help map[string]string
	// Document is the type of the YAML document in the YAML field.
	Document any
	Example  string // One valid input. Empty means {}.
	ReadOnly bool   // The action changes nothing except the audit log.
	// Destructive marks an action that removes access, settings or data, that
	// stops work, or that replaces the complete configuration.
	Destructive bool
	Secrets     []string // Input fields that carry a secret.
	Discloses   []string // Result fields that disclose a secret once.
}

type (
	idInput       struct{ ID string }
	tokenInput    struct{ Token string }
	videoInput    struct{ ID, Key, RunID string }
	describeInput struct{ Action string }
)

// Identifiers in the examples are placeholders in the format of real IDs.
const (
	exampleID    = `"019b5c7e-2a40-7b31-9d52-6f0c8e1a4b27"`
	exampleScope = `"019b5c7e-2a41-7c02-8e14-3b9d7f60a5c1"`
	exampleYAML  = `"Providers:\n  demo: {Name: demo, Mock: true}\nAliases:\n  coding:\n    Name: coding\n    Routes: [{Provider: demo, Model: demo-v1, Context: 8192, Free: true}]\nDefaultAlias: coding\n"`
)

var actionDocs = map[string]actionDoc{
	// Discovery
	"action.describe": {ReadOnly: true, Input: describeInput{},
		Description: "Describe one management action, or all actions when Action is omitted.",
		Example:     `{"Action":"alias.set"}`},

	// Sign-in, people and service accounts
	"login": {Input: identity.Input{}, Fields: []string{"Email", "Password"}, Required: []string{"Email", "Password"},
		Description: "Sign in with a local account. Returns a 12-hour session. Store its Token securely.",
		Example:     `{"Email":"person@example.org","Password":"<password>"}`,
		Secrets:     []string{"Password"}, Discloses: []string{"Token"}},
	"accept": {Input: identity.Input{}, Fields: []string{"Token", "Password"}, Required: []string{"Token", "Password"},
		Description: "Accept an invitation with its ticket and set the password of the new account. Returns a session.",
		Example:     `{"Token":"<ticket from invite>","Password":"<new password>"}`,
		Secrets:     []string{"Token", "Password"}, Discloses: []string{"Token"}},
	"reset": {Destructive: true, Input: identity.Input{}, Fields: []string{"Token", "Password"}, Required: []string{"Token", "Password"},
		Description: "Set a new password with a recovery ticket. Ends all sessions of the account, unlinks its OIDC identity and returns a new session.",
		Example:     `{"Token":"<ticket from recover>","Password":"<new password>"}`,
		Secrets:     []string{"Token", "Password"}, Discloses: []string{"Token"}},
	"oidc.login": {Input: tokenInput{}, Required: []string{"Token"},
		Description: "Sign in with a verified OIDC ID token of a linked account. Returns a session.",
		Example:     `{"Token":"<ID token>"}`,
		Secrets:     []string{"Token"}, Discloses: []string{"Token"}},
	"oidc.link": {Input: tokenInput{}, Required: []string{"Token"},
		Description: "Link an OIDC identity with the same email address to the signed-in account. Returns a new session.",
		Example:     `{"Token":"<ID token>"}`,
		Secrets:     []string{"Token"}, Discloses: []string{"Token"}},
	"identity.list": {ReadOnly: true,
		Description: "List the organizations, teams, workspaces, people, service accounts and permissions that the caller can see. Call it first to find workspace IDs."},
	"organization.create": {Input: identity.Input{}, Fields: []string{"Name"}, Required: []string{"Name"},
		Description: "Create an organization. Only the installation owner can do this.",
		Example:     `{"Name":"Research"}`},
	"team.create": {Input: identity.Input{}, Fields: []string{"Organization", "Name"}, Required: []string{"Organization", "Name"},
		Description: "Create a team and its first workspace in an organization.",
		Example:     `{"Organization":` + exampleScope + `,"Name":"Platform"}`},
	"workspace.create": {Input: identity.Input{}, Fields: []string{"Team", "Name"}, Required: []string{"Team", "Name"},
		Description: "Create a workspace in a team.",
		Example:     `{"Team":` + exampleScope + `,"Name":"Staging"}`},
	"invite": {Input: identity.Input{}, Fields: []string{"Email", "Scope", "Role"}, Required: []string{"Email", "Scope", "Role"},
		Description: "Invite a person to a team or an organization. Returns a ticket that expires after 24 hours. Send it privately.",
		Example:     `{"Email":"person@example.org","Scope":` + exampleScope + `,"Role":"member"}`,
		Discloses:   []string{"Token"}},
	"recover": {Input: identity.Input{}, Fields: []string{"User"}, Required: []string{"User"},
		Description: "Create a password recovery ticket for a person. It expires after 15 minutes. Only the installation owner can do this.",
		Example:     `{"User":` + exampleID + `}`,
		Discloses:   []string{"Token"}},
	"role.bind": {Input: identity.Input{}, Fields: []string{"User", "Scope", "Role"}, Required: []string{"User", "Scope", "Role"},
		Description: "Set the role of a person in a team or an organization.",
		Example:     `{"User":` + exampleID + `,"Scope":` + exampleScope + `,"Role":"admin"}`},
	"role.remove": {Destructive: true, Input: identity.Input{}, Fields: []string{"User", "Scope"}, Required: []string{"User", "Scope"},
		Description: "Remove the role of a person in a team or an organization.",
		Example:     `{"User":` + exampleID + `,"Scope":` + exampleScope + `}`},
	"team.transfer": {Destructive: true, Input: identity.Input{}, Fields: []string{"User", "Scope", "Team", "Role"}, Required: []string{"User", "Scope", "Team", "Role"},
		Description: "Move a person from the team in Scope to the team in Team with a new role.",
		Example:     `{"User":` + exampleID + `,"Scope":` + exampleScope + `,"Team":"019b5c7e-2a42-7d13-9f25-4c0e8a71b6d2","Role":"member"}`},
	"service.create": {Input: identity.Input{}, Fields: []string{"Name", "Scope", "Role", "Permissions", "ExpiresAt"}, Required: []string{"Name", "Scope", "Role", "Permissions"},
		Description: "Create a service account for a program and return its management token. Its permissions cannot exceed its role or the rights of the caller. Only a person can do this.",
		Help:        map[string]string{"Scope": "Team, organization or workspace ID. A workspace ID limits the service account to that workspace. Gateway Cloud accepts only a team or a workspace."},
		Example:     `{"Name":"automation","Scope":` + exampleScope + `,"Role":"admin","Permissions":["view","use","manage"]}`,
		Discloses:   []string{"Token"}},
	"service.revoke": {Destructive: true, Input: identity.Input{}, Fields: []string{"ID"}, Required: []string{"ID"},
		Description: "Delete a service account and its management token. Only a person can do this.",
		Example:     `{"ID":` + exampleID + `}`},
	"session.list": {ReadOnly: true, Description: "List the sessions of the signed-in person."},
	"session.revoke": {Destructive: true, Input: identity.Input{}, Fields: []string{"ID"}, Required: []string{"ID"},
		Description: "End one session of the signed-in person.",
		Example:     `{"ID":` + exampleID + `}`},

	// Hybrid installations
	"hybrid.status": {ReadOnly: true, Description: "Show the Gateway Cloud policy version, its validity and the held deliveries of this installation."},
	"hybrid.replay": {Input: idInput{}, Required: []string{"ID"},
		Description: "Deliver one held Hybrid event again.",
		Example:     `{"ID":` + exampleID + `}`},

	// Providers, credentials and routes
	"catalog.search": {ReadOnly: true, Input: catalog.Input{}, Fields: []string{"Query"},
		Description: "Find provider presets by name or ID. Copy BaseURL, RequiresKey, Operations and, when present, Auth, SessionHeader and ForwardUserAgent of a result to provider.set.",
		Example:     `{"Query":"anthropic"}`},
	"provider.list": {ReadOnly: true, Description: "List the providers of the workspace with the observed health of their models."},
	"provider.set": {Input: providerInput{}, Required: []string{"Name"},
		Description: "Create a provider or replace its complete settings. A real provider needs BaseURL. Set Mock to true for a free test provider.",
		Example:     `{"Name":"openai","BaseURL":"https://api.openai.com","RequiresKey":true,"Operations":["/v1/chat/completions","/v1/responses","/v1/models"],"CreateOnly":true}`},
	"provider.delete": {Destructive: true, Input: nameInput{}, Required: []string{"Name"},
		Description: "Delete a provider that no credential and no alias uses.",
		Example:     `{"Name":"openai"}`},
	"credential.list": {ReadOnly: true, Description: "List the provider credentials without their secrets, with refresh status, remaining quota and cooldown. AccountStatus is the status of an owned account."},
	"credential.set": {Input: credentialInput{}, Required: []string{"Name", "Provider"},
		Description: "Register a provider credential, or rotate the secret of the credential with the same name. Set exactly one of Secret and Ref. An omitted restriction keeps its current value. Set OwnAccount to true only for your own upstream account. Then only your own virtual keys can use it. To change only the Plan or ExpiresAt of your account, send them with Name and Provider and without a secret.",
		Example:     `{"Name":"openai-main","Provider":"openai","Secret":"<provider key>","Account":"main"}`,
		Secrets:     []string{"Secret"}},
	"credential.revoke": {Destructive: true, Input: nameInput{}, Required: []string{"Name"},
		Description: "Delete a provider credential and all routes that use it. An alias without a remaining route is deleted.",
		Example:     `{"Name":"openai-main"}`},
	"account.connect": {Input: connectInput{}, Required: []string{"Service", "Name", "Pool", "OwnAccount"},
		Description: "Connect your own upstream account in one step. Creates the missing providers of the service, saves the key once for all of them and adds the account to your pool. Set exactly one of Secret and Ref. Repeat the call with the same Name to replace the key. Any error leaves everything unchanged.",
		Example:     `{"Service":"opencode-go","Name":"go-1","Pool":"plans","Secret":"<provider key>","OwnAccount":true,"Plan":{"Name":"Go","CycleStart":"2030-01-15T00:00:00Z"}}`,
		Secrets:     []string{"Secret"}},
	"account.usage": {ReadOnly: true, Description: "Show your own accounts with their status, plan windows, renewal date, fee and list value, and the capacity of your pools. A person who manages the workspace also sees the status of other accounts."},
	"pool.list":     {ReadOnly: true, Description: "List the account pools with the availability of each account."},
	"pool.set": {Input: pool{}, Required: []string{"Name"},
		Description: "Create your account pool or replace its complete settings. All members must be your own accounts. An alias route with Pool uses every account of the pool that offers the model.",
		Example:     `{"Name":"plans","Strategy":"reset_soonest","Members":[{"Key":"go-1"},{"Key":"go-2"},{"Key":"metered-1","Tier":1}],"Models":{"glm":["glm-5.3","hf:zai-org/GLM-5.3"]}}`},
	"pool.delete": {Destructive: true, Input: nameInput{}, Required: []string{"Name"},
		Description: "Delete a pool that no alias uses. Its accounts stay registered.",
		Example:     `{"Name":"plans"}`},
	"alias.list": {ReadOnly: true, Description: "List the model aliases with their routes in fallback order."},
	"alias.set": {Input: alias{}, Required: []string{"Name", "Routes"},
		Description: "Create a model alias or replace its complete settings. Clients use the alias name as the model. The providers and credentials of the routes must exist.",
		Example:     `{"Name":"coding","Routes":[{"Provider":"openai","Key":"openai-main","Model":"gpt-example","Context":128000,"Features":["tools","streaming"],"InputUSD":"0.0000025","OutputUSD":"0.00001"}],"Strategy":"priority"}`},
	"alias.delete": {Destructive: true, Input: nameInput{}, Required: []string{"Name"},
		Description: "Delete a model alias. Also clears a default or shadow setting that names it.",
		Example:     `{"Name":"coding"}`},

	// Models
	"model.list": {ReadOnly: true, Input: catalog.Input{}, Fields: []string{"Provider"},
		Description: "List the model catalog of the workspace, for all providers or for one.",
		Example:     `{"Provider":"openai"}`},
	"model.status": {ReadOnly: true, Input: catalog.Input{}, Fields: []string{"Provider"}, Required: []string{"Provider"},
		Description: "Show the last model sync of one provider.",
		Example:     `{"Provider":"openai"}`},
	"model.compare": {ReadOnly: true, Input: catalog.Input{}, Fields: []string{"Models"}, Required: []string{"Models"},
		Description: "Compare 2 to 32 models of the catalog.",
		Example:     `{"Models":[{"Provider":"openai","ID":"gpt-example"},{"Provider":"anthropic","ID":"claude-example"}]}`},
	"model.retirements": {ReadOnly: true, Input: catalog.Input{}, Fields: []string{"Provider", "Days"},
		Description: "List models that are retired or retire within Days (0 to 3650, default 0), with the aliases and keys that use them.",
		Example:     `{"Days":30}`},
	"model.sync": {Input: syncInput{}, Required: []string{"Provider"},
		Description: "Fetch the model list of a provider. Key names the provider credential to use.",
		Example:     `{"Provider":"openai","Key":"openai-main"}`},
	"model.set": {Input: catalog.Input{}, Fields: []string{"Provider", "ID", "InputUSD", "OutputUSD", "CachedUSD", "CacheWriteUSD", "Tiers", "Context", "Features", "RetiresAt", "Deprecated", "Replacement", "Clear"}, Required: []string{"Provider", "ID"},
		Description: "Set catalog values of one model by hand. An omitted field keeps its current value. A value named in Clear returns to the value of the next source.",
		Example:     `{"Provider":"openai","ID":"gpt-example","InputUSD":"0.0000025","OutputUSD":"0.00001","Context":128000}`},
	"model.review": {ReadOnly: true, Input: catalog.Input{}, Fields: []string{"Provider", "All"},
		Description: "List the synchronized price changes that wait for a decision. The current price stays in force until then.",
		Example:     `{"Provider":"openai"}`},
	"model.resolve": {Input: catalog.Input{}, Fields: []string{"Provider", "ID", "Proposal", "Decision"}, Required: []string{"Provider", "ID", "Proposal", "Decision"},
		Description: "Accept a proposed price, or keep the current one. Get ID and Proposal from model.review.",
		Example:     `{"Provider":"openai","ID":"gpt-example","Proposal":"<Proposal from model.review>","Decision":"accept"}`},

	// Virtual keys
	"key.list": {ReadOnly: true, Description: "List the virtual keys with their versions, limits and rotations. Never returns a token."},
	"key.issue": {Input: keys.IssueInput{},
		Description: "Issue a virtual key for inference and return its token. Owner defaults to the caller. Also requires the use permission.",
		Example:     `{"Name":"ci","Models":["gpt-example"],"MicroUSD":5000000,"ExpiresAt":"2030-01-31T00:00:00Z"}`,
		Discloses:   []string{"Token"}},
	"key.update": {Input: keys.UpdateInput{}, Required: []string{"KeyID"},
		Description: "Change the limits of a virtual key. An omitted field keeps its current value. Zero removes a numeric cap.",
		Example:     `{"KeyID":` + exampleID + `,"MicroUSD":10000000}`},
	"key.derive": {Input: keys.DeriveInput{}, Required: []string{"KeyID", "ExpiresAt"},
		Description: "Issue a short-lived child of a virtual key and return its token. The child cannot exceed or outlive its parent. Also requires the use permission.",
		Example:     `{"KeyID":` + exampleID + `,"Name":"task","ExpiresAt":"2030-01-31T00:00:00Z","MicroUSD":500000}`,
		Discloses:   []string{"Token"}},
	"key.rotate": {Destructive: true, Input: keys.RotateInput{}, Fields: []string{"KeyID", "OverlapSeconds"}, Required: []string{"KeyID"},
		Description: "Replace the token of a virtual key and return the new one. The old token stops after OverlapSeconds, or at once by default. Also requires the use permission.",
		Example:     `{"KeyID":` + exampleID + `,"OverlapSeconds":3600}`,
		Discloses:   []string{"Token"}},
	"key.schedule": {Input: keys.RotateInput{}, Required: []string{"KeyID", "Destination", "At"},
		Description: "Schedule a rotation that delivers the new token to a SECRET_STORES entry with the purpose delivery. Also requires the use permission.",
		Example:     `{"KeyID":` + exampleID + `,"Destination":"ci-gateway-key","At":"2030-01-31T00:00:00Z","OverlapSeconds":3600}`},
	"key.cancel": {Input: keys.RotateInput{}, Fields: []string{"KeyID"}, Required: []string{"KeyID"},
		Description: "Cancel the scheduled or unconfirmed rotation of a virtual key.",
		Example:     `{"KeyID":` + exampleID + `}`},
	"key.revoke": {Destructive: true, Input: keys.RevokeInput{}, Required: []string{"KeyID"},
		Description: "Revoke a virtual key and its children, or only the version in VersionID.",
		Example:     `{"KeyID":` + exampleID + `}`},

	// Agent runs
	"run.list": {ReadOnly: true, Description: "List the agent runs with their caps and usage."},
	"run.get": {ReadOnly: true, Input: keys.RunInput{}, Required: []string{"RunID"},
		Description: "Show a run and its children with their requests, tool calls and usage.",
		Example:     `{"RunID":` + exampleID + `}`},
	"run.start": {Input: keys.StartInput{}, Required: []string{"KeyID"},
		Description: "Start an agent run with its own caps. Send its ID in the X-Delino-Gateway-Run header of each request.",
		Example:     `{"KeyID":` + exampleID + `,"MicroUSD":2000000}`},
	"run.stop": {Destructive: true, Input: keys.RunInput{}, Required: []string{"RunID"},
		Description: "Stop a run and its children. Cancels their queued requests, blocks new ones and revokes their derived keys.",
		Example:     `{"RunID":` + exampleID + `}`},
	"run.confirm": {Input: keys.RunInput{}, Required: []string{"RunID"},
		Description: "Record that the external runtime of a stopped run ended.",
		Example:     `{"RunID":` + exampleID + `}`},
	"tool.record": {Input: keys.Tool{}, Fields: []string{"RunID", "RequestID", "CallID", "Name", "Rule", "Outcome", "DurationMS"}, Required: []string{"RunID", "RequestID", "CallID", "Name", "Outcome"},
		Description: "Record the outcome of a tool call in a run. A blocked call also needs Rule. Never send tool arguments or results.",
		Example:     `{"RunID":` + exampleID + `,"RequestID":"019b5c7e-2a43-7e24-8a36-5d1f9b82c7e3","CallID":"call_1","Name":"search","Outcome":"success","DurationMS":120}`},

	// Policy and configuration
	"policy.get": {ReadOnly: true, Input: policyQuery{},
		Description: "Show the inherited, direct and effective policy of the workspace, a key or a customer.",
		Example:     `{"Key":` + exampleID + `}`},
	"policy.set": {Input: policy{},
		Description: "Replace the complete policy of a key, a customer or, without both, the workspace.",
		Example:     `{"Access":{"Models":["gpt-example"]},"Limits":{"RPM":60,"Windows":[{"Period":"daily","Amount":10000000,"Reset":"00:00","TimeZone":"UTC","Action":"block","Thresholds":[80]}]}}`},
	"config.get":     {ReadOnly: true, Description: "Show the complete settings of the workspace. Contains no credential secret."},
	"config.history": {ReadOnly: true, Description: "List the applied configuration revisions with their documents."},
	"config.import": {ReadOnly: true, Input: config.Request{}, Fields: []string{"YAML"}, Required: []string{"YAML"},
		Description: "Read a LiteLLM configuration in YAML and propose routes. It changes nothing and discards credentials.",
		Example:     `{"YAML":"model_list:\n  - model_name: coding\n    litellm_params: {model: openai/gpt-example}\n"}`},
	"config.preview": {ReadOnly: true, Input: config.Request{}, Fields: []string{"YAML"}, Required: []string{"YAML"}, Document: settings{},
		Description: "Validate a complete workspace configuration in YAML. Returns the changed paths and the Confirmation for config.apply.",
		Example:     `{"YAML":` + exampleYAML + `}`},
	"config.apply": {Destructive: true, Input: config.Request{}, Fields: []string{"YAML", "Confirmation"}, Required: []string{"YAML", "Confirmation"}, Document: settings{},
		Description: "Replace the complete workspace configuration with a previewed YAML document. Also requires the manage permission.",
		Example:     `{"YAML":` + exampleYAML + `,"Confirmation":"<Confirmation from config.preview>"}`},
	"config.rollback": {Destructive: true, Input: config.Request{}, Fields: []string{"Version", "Confirmation"}, Required: []string{"Version"},
		Description: "Preview an earlier revision. Repeat with its Confirmation to replace the current configuration. Also requires the manage permission.",
		Example:     `{"Version":1}`},
	"backup.create": {ReadOnly: true, Input: backupInput{}, Fields: []string{"Password"}, Required: []string{"Password"},
		Description: "Create an encrypted archive of the workspace settings and usage. Also requires the view permission. The archive contains no usable credential. The call fails when the archive is larger than 63 MiB of Base64 text.",
		Example:     `{"Password":"<archive password>"}`,
		Secrets:     []string{"Password"}},
	"backup.restore": {Destructive: true, Input: backupInput{}, Required: []string{"Password", "Archive"},
		Description: "Preview an archive. Repeat with its Confirmation to replace the settings and usage of the workspace. Set SourceWorkspace to restore into a different, empty workspace. The request can have up to 64 MiB. Also requires the manage permission.",
		Example:     `{"Password":"<archive password>","Archive":"ZXhhbXBsZQ=="}`,
		Secrets:     []string{"Password"}},
	"cache.invalidate": {Description: "Discard all cached responses of the workspace."},

	// Requests, usage and cost
	"request.list": {ReadOnly: true, Description: "List the retained requests with routing attempts, status, tokens and cost. Contains no content."},
	"request.get": {ReadOnly: true, Input: idInput{}, Required: []string{"ID"},
		Description: "Show one request with its routing attempts. The ID is the X-Request-ID of the inference response.",
		Example:     `{"ID":` + exampleID + `}`},
	"video.cancel": {Input: videoInput{}, Required: []string{"ID", "Key"},
		Description: "Request the cancellation of a video job of a virtual key. The provider may not support it.",
		Example:     `{"ID":` + exampleID + `,"Key":` + exampleScope + `}`},
	"usage.get": {ReadOnly: true, Input: metering.Query{},
		Description: "Total the usage and cost that match the filters, optionally grouped by GroupBy.",
		Example:     `{"From":"2030-01-01T00:00:00Z","To":"2030-02-01T00:00:00Z","GroupBy":"model"}`},
	"usage.list": {ReadOnly: true, Input: metering.Query{}, Fields: []string{"From", "To", "Customer", "Account", "Provider", "Key", "Run", "Alias", "Model", "ProviderKey", "Team", "User", "Tags"},
		Description: "List the usage records that match the filters, newest first.",
		Example:     `{"From":"2030-01-01T00:00:00Z","Provider":"openai"}`},
	"usage.reconcile": {Input: reconcileInput{}, Required: []string{"ID", "ChargeUSD"},
		Description: "Settle a request with an unknown cost with the charge that the provider confirmed.",
		Example:     `{"ID":` + exampleID + `,"ChargeUSD":"0.0125"}`},
	"billing.get": {ReadOnly: true, Input: metering.StatementInput{}, Fields: []string{"Account", "Provider", "Currency", "From", "To"}, Required: []string{"Account", "Currency", "From", "To"},
		Description: "Compare a provider statement with the recorded usage of the same period.",
		Example:     `{"Account":"openai/main","Provider":"openai","Currency":"USD","From":"2030-01-01T00:00:00Z","To":"2030-02-01T00:00:00Z"}`},
	"billing.set": {Input: metering.StatementInput{}, Required: []string{"Account", "Currency", "From", "To", "MicroUSD"},
		Description: "Enter the total of a provider statement for a period and compare it with the recorded usage.",
		Example:     `{"Account":"openai/main","Provider":"openai","Currency":"USD","From":"2030-01-01T00:00:00Z","To":"2030-02-01T00:00:00Z","MicroUSD":12500000}`},
	"budget.alerts": {ReadOnly: true, Description: "List the budget thresholds that the workspace reached."},
	"audit.list":    {ReadOnly: true, Description: "List the management actions of the workspace. Of the refused and anonymous calls, only the newest are kept. Without a workspace, the installation owner sees all actions and, in rows with Count, the totals of refused calls."},

	// Tests of routes
	"estimate": {ReadOnly: true, Input: simulateInput{}, Required: []string{"Key"},
		Description: "Estimate the cost of a request without sending it. Use Text, or a native request in Body with Path. Without Model it uses the default alias.",
		Example:     `{"Key":` + exampleID + `,"Model":"coding","Text":"Hello","MaxTokens":256}`},
	"simulate": {ReadOnly: true, Input: simulateInput{}, Required: []string{"Key"},
		Description: "Show which route a request would take, which routes are denied and whether the gateway would accept it, without sending it. Use Text, or a native request in Body with Path. Without Model it uses the default alias.",
		Example:     `{"Key":` + exampleID + `,"Model":"coding","Text":"Hello","MaxTokens":256}`},
	"playground": {Input: playgroundInput{}, Required: []string{"Token", "Text", "Models", "Confirm"},
		Description: "Send one text to 1 to 16 model aliases with a virtual key and compare the answers. Each real call can cost money.",
		Example:     `{"Token":"<virtual key token>","Text":"Hello","Models":["coding"],"Confirm":true}`,
		Secrets:     []string{"Token"}},
	"shadow.compare": {ReadOnly: true, Input: periodInput{},
		Description: "Compare the results of shadow requests with the primary requests of a period.",
		Example:     `{"From":"2030-01-01T00:00:00Z","To":"2030-02-01T00:00:00Z"}`},

	// Monitoring
	"monitor.get": {ReadOnly: true, Description: "Show the alert rules, the public status fields, the pending or held webhook deliveries, the number of discarded held deliveries and the recorded alerts of rules without a webhook."},
	"status.get":  {ReadOnly: true, Description: "Show the health, availability and incidents of each provider model."},
	"monitor.configure": {Input: monitor.Config{},
		Description: "Replace all alert rules and all public status entries of the workspace. A rule without Destination records its alerts for monitor.get. Gateway Cloud supports only such rules and no public status entries.",
		Example:     `{"Rules":[{"Name":"budget","Kind":"budget","Threshold":80},{"Name":"outage","Kind":"incident","Threshold":3}]}`},
	"monitor.replay": {Input: monitor.ReplayInput{}, Required: []string{"ID"},
		Description: "Deliver one held webhook event again.",
		Example:     `{"ID":` + exampleID + `}`},
}

// inputNotes adds the facts that the decoder types cannot express.
var inputNotes = schema.Notes{
	Required: map[reflect.Type][]string{
		reflect.TypeFor[provider]():            {"Name"},
		reflect.TypeFor[alias]():               {"Name", "Routes"},
		reflect.TypeFor[route]():               {"Model"},
		reflect.TypeFor[pool]():                {"Name", "Owner"},
		reflect.TypeFor[poolMember]():          {"Key"},
		reflect.TypeFor[routing.Rule]():        {"Name", "Model"},
		reflect.TypeFor[guard.Rule]():          {"ID", "Pattern", "Action"},
		reflect.TypeFor[ledger.Window]():       {"Period", "Amount", "Reset", "TimeZone", "Action"},
		reflect.TypeFor[plans.Window]():        {"Kind", "Anchor"},
		reflect.TypeFor[catalog.Selection]():   {"Provider", "ID"},
		reflect.TypeFor[metering.PriceTier]():  {"AboveInput"},
		reflect.TypeFor[monitor.Rule]():        {"Name", "Kind", "Threshold"},
		reflect.TypeFor[monitor.Publication](): {"Provider", "Model", "Label", "Fields"},
		reflect.TypeFor[grantMapping]():        {"SourceUser", "SourceScope", "User", "Role"},
	},
	Help: map[string]string{
		"gateway.alias.LocalOnly":            "Accept only self-hosted (Local) or Mock providers.",
		"gateway.alias.Routes":               "Routes in fallback order. Do not mix Mock and real providers.",
		"gateway.credentialInput.Account":    "Name of the upstream account. It cannot change later.",
		"gateway.credentialInput.Keys":       "IDs of the virtual keys that can use the credential. Omit for no restriction.",
		"gateway.credentialInput.Endpoints":  "Other providers of the same vendor that accept this key, such as its Anthropic format. They share one quota and cooldown.",
		"gateway.credentialInput.OwnAccount": "True states that this upstream account belongs to you and that the provider's terms allow its use through a gateway. False makes the credential shared.",
		"gateway.credentialInput.Owner":      "Only your own ID is valid. Omit it.",
		"gateway.connectInput.Name":          "Name of the credential. The name of an account of yours replaces its key.",
		"gateway.connectInput.OwnAccount":    "Must be true. It states that this upstream account belongs to you and that the provider's terms allow its use through a gateway.",
		"gateway.connectInput.Pool":          "Name of your pool. The call creates it when it does not exist.",
		"gateway.connectInput.Ref":           "Name of a SECRET_STORES entry on the gateway host. Its Origin must be the origin of the service's base URL.",
		"gateway.connectInput.Service":       "Service or ID of a catalog.search result.",
		"gateway.connectInput.Tier":          "Tier in the pool. The default is 0 for a subscription and 1 for a metered key.",
		"gateway.pool.Models":                "Upstream model IDs by the model name that a route uses. An account serves the first ID that its provider offers.",
		"gateway.pool.Owner":                 "Person who owns the accounts. Omit it in pool.set.",
		"gateway.pool.Strategy":              "Order of the accounts for a new session. The default is reset_soonest.",
		"gateway.poolMember.Key":             "Name of your credential.",
		"gateway.poolMember.Tier":            "A higher tier serves only when no account of a lower tier can.",
		"gateway.route.Pool":                 "Name of an account pool. It replaces Provider and Key.",
		"gateway.credentialInput.QuotaGroup": "Credentials with the same group share one provider quota.",
		"gateway.credentialInput.Ref":        "Name of a SECRET_STORES entry on the gateway host. Its Origin must be the origin of the provider's base URL.",
		"gateway.credentialInput.Users":      "IDs of the people that can use the credential. Omit for no restriction.",
		"gateway.grantMapping.SourceScope":   "Team or organization ID in the archive.",
		"gateway.policy.Customer":            "Customer ID that the policy applies to.",
		"gateway.policy.Key":                 "Virtual key ID that the policy applies to.",
		"gateway.policy.Priorities":          "Queue priority names that the key can request.",
		"gateway.policy.TrustedCustomer":     "Accept the X-Delino-Gateway-Customer header from this key.",
		"catalog.Input.All":                  "Include the changes for which someone kept the current price.",
		"catalog.Input.Proposal":             "Proposal value from model.review.",
		"catalog.Input.Clear":                "Names of manual values to remove, such as InputUSD.",
		"gateway.provider.Auth":              "How the provider key is sent. Omit for the header of the native protocol.",
		"gateway.provider.BaseURL":           "HTTPS API root without credentials, a query or a fragment.",
		"gateway.provider.ForwardUserAgent":  "Send the User-Agent header of the client to the provider.",
		"gateway.provider.Local":             "The provider processes requests on your own hosts.",
		"gateway.provider.Mock":              "Answer from Steps without an upstream call or a cost.",
		"gateway.provider.Operations":        "Allowed inference paths. The default allows only /v1/chat/completions.",
		"gateway.provider.SessionHeader":     "Header in which the provider expects a stable ID for each conversation.",
		"gateway.providerInput.CreateOnly":   "Fail if a provider with this name exists.",
		"gateway.route.Context":              "Context limit in tokens.",
		"gateway.route.Features":             "Verified features, such as tools, streaming, images, structured_outputs and reasoning.",
		"gateway.route.Key":                  "Name of the provider credential.",
		"gateway.route.Model":                "Model ID of the provider.",
		"gateway.route.Priority":             "Lower numbers run first.",
		"gateway.simulateInput.Key":          "Virtual key ID, not its token.",
		"gateway.simulateInput.Model":        "Model alias.",
		"gateway.simulateInput.Path":         "Inference path. The default is /v1/chat/completions.",
		"gateway.settings.StoreResults":      "Allow the response cache. Needs a positive CacheSeconds.",
		"gateway.syncInput.Key":              "Name of the provider credential.",
		"gateway.videoInput.Key":             "Virtual key ID, not its token.",
		"identity.input.ExpiresAt":           "Expiry of the token, at most 365 days away. Omit for no expiry.",
		"identity.input.Scope":               "Team or organization ID.",
		"keys.Caps.MicroUSD":                 "Cost cap in micro-USD. 1000000 is 1 USD. 0 means no cap at this level.",
		"keys.Caps.Requests":                 "Request cap. 0 means no cap at this level.",
		"keys.Caps.Tokens":                   "Token cap. 0 means no cap at this level.",
		"keys.Policy.Models":                 "Provider model IDs that the key can use. Omit to inherit. An empty list grants none.",
		"keys.Policy.Providers":              "Providers that the key can use. Omit to inherit. An empty list grants none.",
		"keys.StartInput.Runtime":            "Name of the WEBHOOKS entry that receives the stop event.",
		"ledger.Limits.Budget":               "Lifetime cost cap in micro-USD. 0 means no cap.",
		"ledger.Limits.RPM":                  "Requests per minute. 0 means no limit.",
		"ledger.Limits.TPM":                  "Tokens per minute. 0 means no limit.",
		"ledger.Window.Amount":               "Cost cap of the window in micro-USD. 0 is an explicit zero balance.",
		"ledger.Window.Reset":                "Local time of the reset as HH:MM.",
		"ledger.Window.Thresholds":           "Alert percentages from 1 to 100.",
		"ledger.Window.TimeZone":             "IANA time zone name, such as UTC.",
		"metering.PriceTier.AboveInput":      "The rates of the tier apply to the whole request when its total input tokens exceed this number.",
		"metering.Query.GroupBy":             "workspace, user, team, customer, key, providerkey, model, alias, provider, account, run or tag:NAME.",
		"metering.Query.To":                  "Exclusive end of the period.",
		"metering.StatementInput.Currency":   "Only USD is supported.",
		"metering.StatementInput.MicroUSD":   "Statement total in micro-USD. 1000000 is 1 USD.",
		"metering.StatementInput.To":         "Exclusive end of the period.",
		"monitor.Rule.Destination":           "Name of a WEBHOOKS entry on the gateway host. Omit it and MaxAttempts to record the alerts without a webhook.",
		"monitor.Rule.Dimension":             "Only for the kind anomaly.",
		"monitor.Rule.MaxAttempts":           "Delivery attempts from 1 to 20. Required with Destination.",
		"monitor.Rule.Metric":                "For anomaly: requests, tokens, cost or error_rate. For pool: unavailable (default) or depletion.",
		"monitor.Rule.Threshold":             "Budget percentage, days before retirement, key expiry or plan renewal, consecutive failures, a multiple above 1 of the anomaly baseline, the percentage of unavailable accounts in a pool, or the hours before its projected depletion.",
		"plans.Plan.CycleMonths":             "Length of a billing cycle in months. The default is 1.",
		"plans.Plan.CycleStart":              "Start of any billing cycle, or the next renewal date.",
		"plans.Plan.FeeUSD":                  "Fee of one billing cycle in USD as a decimal string.",
		"plans.Plan.Name":                    "Name of the tier. A tier from Plans of catalog.search supplies its documented fee and windows.",
		"plans.Window.Anchor":                "first_use starts with the first request after the previous window. rolling looks back. calendar starts at midnight, on Monday or on the first of the month. cycle follows the billing cycle.",
		"plans.Window.LimitUSD":              "Allowance at list prices in USD. Omit it when the vendor does not publish one.",
		"plans.Window.TimeZone":              "IANA time zone of a calendar window. The default is UTC.",
		"gateway.credentialInput.ExpiresAt":  "Expiry of the provider key, for alerts. Only for your own account.",
		"gateway.credentialInput.Plan":       "Plan of your own account. An empty object removes it.",
		"gateway.connectInput.ExpiresAt":     "Expiry of the provider key, for alerts.",
		"gateway.connectInput.Plan":          "Plan of the account. Omit it for the documented windows of the service.",
		"CacheWriteUSD":                      "USD per token that is written to the provider cache. Without it, the input rate applies, or 1.25 times that rate to Anthropic-style writes. A 1-hour write costs at least 2 times the input rate unless this rate is 0.",
		"CachedUSD":                          "USD per token that is read from the provider cache. Without it, the input rate applies.",
		"Confirmation":                       "Confirmation value of the preview.",
		"InputUSD":                           "USD per input token as a decimal string. 0.0000025 is 2.50 USD per million tokens.",
		"OutputUSD":                          "USD per output token as a decimal string.",
		"Tiers":                              "Rates for requests with a large input, ordered by AboveInput. At most 16.",
		"OverlapSeconds":                     "Seconds that the old token stays valid.",
	},
}
