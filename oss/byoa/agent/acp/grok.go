// SPDX-License-Identifier: Apache-2.0

package acp

import (
	"context"
	"strings"
	"sync/atomic"
	"time"

	"github.com/delinoio/mono/oss/byoa/agent"
	byoav1 "github.com/delinoio/mono/protos/delino/byoa/v1"
)

// loginPollInterval is the time between two requests for the login page.
const loginPollInterval = 200 * time.Millisecond

// NewGrok returns the driver for Grok Build. The methods `_x.ai/auth/*` are
// extensions of Grok Build; its source is https://github.com/xai-org/grok-build.
func NewGrok(options Options) *Driver {
	return newDriver(profile{
		agent:   byoav1.Agent_AGENT_GROK,
		command: "grok",
		// A leader process is shared with other programs, so it would not have
		// the policy of this byoa process.
		args:           []string{"agent", "--no-leader", "stdio"},
		homeDirs:       []string{".grok/bin"},
		minimumVersion: "1.0.45",
		loginMethods:   []byoav1.LoginMethod{byoav1.LoginMethod_LOGIN_METHOD_BROWSER},
		logout:         true,
		// These values win over the permission mode in the configuration of the
		// user, which can approve every action.
		sessionMeta: map[string]any{"yoloMode": false, "autoMode": false},
		opened:      grokAsk,
		account:     grokAccount,
		login:       grokLogin,
		signOut:     grokSignOut,
	}, options)
}

// grokAsk turns the asking mode on.
//
// Workaround: Grok Build 1.0.104 also reads `permissions.defaultMode` of the
// Claude Code settings. The value "auto" starts each session in the auto mode,
// which approves actions without the user, and neither `autoMode: false` in
// `_meta`, `--permission-mode default` nor GROK_AUTO_PERMISSION_MODE=0 changes
// that. Scope: every session, because the driver does not read the settings.
// Remove this function when `_meta.autoMode: false` wins over the settings.
func grokAsk(c *client, session string) {
	c.conn.Notify("_x.ai/yolo_mode_changed", map[string]any{
		"sessionId": session, "yolo_mode": false, "auto_mode": false, "permission_mode": "ask",
	})
}

func grokAccount(ctx context.Context, c *client, status *byoav1.AgentStatus) error {
	var info struct {
		MethodID string `json:"methodId"`
		Email    string `json:"email"`
		TeamName string `json:"teamName"`
	}
	if err := c.conn.Call(ctx, "_x.ai/auth/info", map[string]any{}, &info); err != nil {
		return err
	}
	if info.MethodID == "" {
		// Grok Build 2 selects the method only for the first session.
		info.MethodID = c.initialize.Meta.DefaultAuthMethodID
	}
	switch info.MethodID {
	case "":
		status.LoginState = byoav1.LoginState_LOGIN_STATE_LOGGED_OUT
	case "xai.api_key":
		status.LoginState = byoav1.LoginState_LOGIN_STATE_LOGGED_IN
		status.Account = &byoav1.Account{Kind: byoav1.AccountKind_ACCOUNT_KIND_API_KEY}
	default:
		status.LoginState = byoav1.LoginState_LOGIN_STATE_LOGGED_IN
		status.Account = &byoav1.Account{Kind: byoav1.AccountKind_ACCOUNT_KIND_SUBSCRIPTION, DisplayName: info.Email}
		if info.Email == "" {
			status.Account.DisplayName = info.TeamName
		}
	}
	return nil
}

var loginSequence atomic.Uint64

func grokLogin(ctx context.Context, c *client, progress func(*byoav1.LoginProgress)) error {
	method := ""
	for _, advertised := range c.initialize.AuthMethods {
		if advertised.ID == "grok.com" || advertised.ID == "oidc" {
			method = advertised.ID
		}
	}
	if method == "" {
		return agent.Errorf(byoav1.ErrorCode_ERROR_CODE_UNSUPPORTED_FEATURE, "the configuration of grok permits no login")
	}
	sequence := loginSequence.Add(1)
	attempt, stop := context.WithCancel(context.WithoutCancel(ctx))
	defer stop()
	ended := make(chan error, 1)
	go func() {
		ended <- c.conn.Call(attempt, "authenticate", map[string]any{
			"methodId": method,
			"_meta":    map[string]any{"force_interactive": true, "request_seq": sequence},
		}, nil)
	}()
	// Grok Build has the page only after the login started, and it returns no
	// page before that.
	pages := make(chan string, 1)
	go func() {
		for attempt.Err() == nil {
			var response struct {
				AuthURL string `json:"auth_url"`
			}
			if c.conn.Call(attempt, "_x.ai/auth/get_url", map[string]any{}, &response) != nil {
				return
			}
			if response.AuthURL != "" {
				pages <- response.AuthURL
				return
			}
			select {
			case <-time.After(loginPollInterval):
			case <-attempt.Done():
			}
		}
	}()
	for {
		select {
		case page := <-pages:
			// The client opens the page, so another scheme is not safe.
			if strings.HasPrefix(page, "https://") {
				progress(&byoav1.LoginProgress{Step: &byoav1.LoginProgress_Browser{Browser: &byoav1.BrowserLogin{Url: page}}})
			}
		case err := <-ended:
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if err != nil {
				return agent.Errorf(byoav1.ErrorCode_ERROR_CODE_LOGIN_FAILED, "the login to Grok Build failed or expired")
			}
			return nil
		case <-ctx.Done():
			cancel, done := context.WithTimeout(context.WithoutCancel(ctx), agent.CancelTimeout)
			defer done()
			_ = c.conn.Call(cancel, "_x.ai/auth/cancel", map[string]any{"request_seq": sequence}, nil)
			return ctx.Err()
		}
	}
}

func grokSignOut(ctx context.Context, c *client) error {
	if err := c.conn.Call(ctx, "_x.ai/auth/logout", map[string]any{}, nil); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return agent.Errorf(byoav1.ErrorCode_ERROR_CODE_AGENT_FAILED, "grok did not log out")
	}
	return nil
}
