// SPDX-License-Identifier: Apache-2.0

package acp

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"regexp"
	"strings"

	"github.com/delinoio/mono/oss/byoa/agent"
	byoav1 "github.com/delinoio/mono/protos/delino/byoa/v1"
)

// The minimum versions are the oldest versions that were tested with this
// driver.

var fullCapabilities = []byoav1.AgentCapability{
	byoav1.AgentCapability_AGENT_CAPABILITY_PERMISSION_REQUESTS,
	byoav1.AgentCapability_AGENT_CAPABILITY_RESUME_SESSION,
	byoav1.AgentCapability_AGENT_CAPABILITY_LOGOUT,
}

// NewGrok returns the driver of Grok Build.
func NewGrok(path string, log *slog.Logger) *Driver {
	return newDriver(profile{
		agent: byoav1.Agent_AGENT_GROK, name: "grok", minimum: "1.0.116",
		// The flag overrides an automatic mode in the settings of the user.
		// `--no-leader` keeps the process separate from other clients. byoa never
		// updates an agent.
		arguments:    []string{"--no-auto-update", "--permission-mode", "default", "agent", "--no-leader", "stdio"},
		loginMethods: []byoav1.LoginMethod{byoav1.LoginMethod_LOGIN_METHOD_DEVICE_CODE},
		capabilities: fullCapabilities,
		sessionMeta:  map[string]any{"yoloMode": false},
		account:      grokAccount,
		login:        grokLogin,
		logout:       []string{"logout"},
	}, path, log)
}

// grokAccount reads the credential that Grok selected at its start. It is null
// when Grok has none.
func grokAccount(ctx context.Context, d *Driver, _ agent.Executable) (byoav1.LoginState, *byoav1.Account) {
	c, release, err := d.ask.Acquire(ctx, true)
	if err != nil {
		return byoav1.LoginState_LOGIN_STATE_UNKNOWN, nil
	}
	defer release()
	var meta map[string]json.RawMessage
	if json.Unmarshal(c.initialized.Meta, &meta) != nil || meta["defaultAuthMethodId"] == nil {
		return byoav1.LoginState_LOGIN_STATE_UNKNOWN, nil
	}
	var method string
	if json.Unmarshal(meta["defaultAuthMethodId"], &method) != nil || method == "" {
		return byoav1.LoginState_LOGIN_STATE_LOGGED_OUT, nil
	}
	kind := byoav1.AccountKind_ACCOUNT_KIND_SUBSCRIPTION
	if method == "xai.api_key" {
		kind = byoav1.AccountKind_ACCOUNT_KIND_API_KEY
	}
	return byoav1.LoginState_LOGIN_STATE_LOGGED_IN, &byoav1.Account{Kind: kind}
}

var (
	urlPattern  = regexp.MustCompile(`https://\S+`)
	codePattern = regexp.MustCompile(`^[A-Z0-9]{3,}(?:-[A-Z0-9]{3,})+$`)
)

// grokLogin reads the page and the code from the text of `grok login`.
func grokLogin(ctx context.Context, _ *Driver, path string, progress func(*byoav1.LoginProgress)) error {
	var page string
	return agent.Follow(ctx, path, []string{"login", "--device-auth"}, func(line string) {
		line = strings.TrimSpace(line)
		if page == "" {
			page = urlPattern.FindString(line)
			return
		}
		if codePattern.MatchString(line) {
			progress(&byoav1.LoginProgress{Step: &byoav1.LoginProgress_DeviceCode{DeviceCode: &byoav1.DeviceCodeLogin{
				VerificationUrl: page, UserCode: line,
			}}})
		}
	})
}

// NewAntigravity returns the driver of Google Antigravity CLI.
func NewAntigravity(path string, log *slog.Logger) *Driver {
	return newDriver(profile{
		agent: byoav1.Agent_AGENT_ANTIGRAVITY, name: "agy", minimum: "1.6.4",
		arguments:    []string{"acp"},
		loginMethods: []byoav1.LoginMethod{byoav1.LoginMethod_LOGIN_METHOD_BROWSER},
		capabilities: fullCapabilities,
		askMode:      "default",
		account:      antigravityAccount,
		login:        antigravityLogin,
		logout:       []string{"logout"},
	}, path, log)
}

// signedInPattern matches "Signed in as user@example.com (Google OAuth)."
var signedInPattern = regexp.MustCompile(`Signed in as (\S+) \(([^)]+)\)`)

func antigravityAccount(ctx context.Context, _ *Driver, executable agent.Executable) (byoav1.LoginState, *byoav1.Account) {
	output, code, err := agent.Output(ctx, executable.Path, "login", "--status")
	if err != nil {
		// The command exits with 1 when the user is not logged in.
		if code == 1 {
			return byoav1.LoginState_LOGIN_STATE_LOGGED_OUT, nil
		}
		return byoav1.LoginState_LOGIN_STATE_UNKNOWN, nil
	}
	account := &byoav1.Account{Kind: byoav1.AccountKind_ACCOUNT_KIND_OTHER}
	if match := signedInPattern.FindStringSubmatch(output); match != nil {
		account.DisplayName = match[1]
		if match[2] == "Google OAuth" {
			account.Kind = byoav1.AccountKind_ACCOUNT_KIND_SUBSCRIPTION
		}
	}
	return byoav1.LoginState_LOGIN_STATE_LOGGED_IN, account
}

// antigravityLogin runs `agy login`, which opens the browser itself and
// prints the page.
func antigravityLogin(ctx context.Context, _ *Driver, path string, progress func(*byoav1.LoginProgress)) error {
	found := false
	return agent.Follow(ctx, path, []string{"login"}, func(line string) {
		if page := urlPattern.FindString(line); page != "" && !found {
			found = true
			progress(&byoav1.LoginProgress{Step: &byoav1.LoginProgress_Browser{Browser: &byoav1.BrowserLogin{
				Url: page, OpenedByAgent: true,
			}}})
		}
	})
}

// OpenCode permits every action by default, so byoa must make it ask. The last
// matching rule has priority, so these rules also replace the general rules of
// the user. The rules that the user gave to one OpenCode agent stay active.

// openCodePermission is the value of OPENCODE_PERMISSION for OpenCode 1.
const openCodePermission = `{"*":"ask","read":{"*":"allow","*.env":"ask","*.env.*":"ask","*.env.example":"allow"},` +
	`"glob":"allow","grep":"allow","list":"allow","lsp":"allow","skill":"allow","todowrite":"allow","question":"deny"}`

// openCodeRules are the rules for OpenCode 2, which ignores OPENCODE_PERMISSION.
const openCodeRules = `[{"action":"*","resource":"*","effect":"ask"},` +
	`{"action":"read","resource":"*","effect":"allow"},{"action":"read","resource":"*.env","effect":"ask"},` +
	`{"action":"read","resource":"*.env.*","effect":"ask"},{"action":"read","resource":"*.env.example","effect":"allow"},` +
	`{"action":"glob","resource":"*","effect":"allow"},{"action":"grep","resource":"*","effect":"allow"},` +
	`{"action":"skill","resource":"*","effect":"allow"},{"action":"question","resource":"*","effect":"deny"}]`

// openCodeConfig adds the rules to the value of OPENCODE_CONFIG_CONTENT, which
// can hold other settings of the user, for example a provider.
func openCodeConfig(inherited string) (string, error) {
	config := map[string]json.RawMessage{}
	var rules, own []json.RawMessage
	if strings.TrimSpace(inherited) != "" && json.Unmarshal([]byte(inherited), &config) != nil ||
		len(config["permissions"]) > 0 && json.Unmarshal(config["permissions"], &rules) != nil {
		// Without the rules OpenCode would act without asking, and without the
		// settings it would use another configuration than the user expects.
		return "", agent.Errorf(byoav1.ErrorCode_ERROR_CODE_AGENT_FAILED, "OPENCODE_CONFIG_CONTENT is not a valid JSON configuration")
	}
	if config == nil {
		config = map[string]json.RawMessage{}
	}
	if err := json.Unmarshal([]byte(openCodeRules), &own); err != nil {
		return "", err
	}
	merged, err := json.Marshal(append(rules, own...))
	if err != nil {
		return "", err
	}
	config["permissions"] = merged
	value, err := json.Marshal(config)
	return string(value), err
}

// openCodeAskEnvironment fails for a version whose rules are unknown, because
// OpenCode would then act without asking.
func openCodeAskEnvironment(version string) ([]string, error) {
	switch major, _, _ := strings.Cut(version, "."); major {
	case "1":
		return []string{"OPENCODE_PERMISSION=" + openCodePermission}, nil
	case "2":
		config, err := openCodeConfig(os.Getenv("OPENCODE_CONFIG_CONTENT"))
		if err != nil {
			return nil, err
		}
		return []string{"OPENCODE_CONFIG_CONTENT=" + config}, nil
	default:
		return nil, agent.Errorf(byoav1.ErrorCode_ERROR_CODE_AGENT_INCOMPATIBLE,
			"byoa cannot make this version of opencode ask for permission")
	}
}

// NewOpenCode returns the driver of OpenCode.
func NewOpenCode(path string, log *slog.Logger) *Driver {
	return newDriver(profile{
		agent: byoav1.Agent_AGENT_OPENCODE, name: "opencode", minimum: "1.19.0",
		arguments: []string{"acp"},
		capabilities: []byoav1.AgentCapability{
			byoav1.AgentCapability_AGENT_CAPABILITY_PERMISSION_REQUESTS,
			byoav1.AgentCapability_AGENT_CAPABILITY_RESUME_SESSION,
		},
		// An automatic run has no such value. The deny rules of the user then
		// stay active, and Execution answers the remaining requests.
		askEnvironment: openCodeAskEnvironment,
		account: func(context.Context, *Driver, agent.Executable) (byoav1.LoginState, *byoav1.Account) {
			// OpenCode works without a login, because it has free models. The user
			// adds other providers in OpenCode.
			return byoav1.LoginState_LOGIN_STATE_LOGGED_IN, &byoav1.Account{Kind: byoav1.AccountKind_ACCOUNT_KIND_OTHER}
		},
		login: func(context.Context, *Driver, string, func(*byoav1.LoginProgress)) error {
			return errors.New("opencode has no login")
		},
	}, path, log)
}
