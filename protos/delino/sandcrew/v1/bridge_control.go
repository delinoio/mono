// SPDX-License-Identifier: Apache-2.0

package sandcrewv1

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
)

const (
	BridgeControlKeyEnv  = "SANDCREW_CONTROL_PUBLIC_KEY"
	BridgeStartDigestEnv = "SANDCREW_START_DIGEST"
	BridgeControlMinor   = 3
	ClaudeAskModeID      = "default"
	ClaudeReadOnlyModeID = "plan"
	CodexAskModeID       = "workspace-write"
	CodexReadOnlyModeID  = "read-only"
)

const BridgePromptCorrelationMinor = 4

// RequiresControlSignature covers direct mode changes, permission answers and
// configuration options, which can select the same modes as set_mode.
func (in *BridgeInput) RequiresControlSignature() bool {
	switch in.GetInput().(type) {
	case *BridgeInput_SetMode, *BridgeInput_PermissionAnswer, *BridgeInput_SetConfigOption:
		return true
	default:
		return false
	}
}

// BridgeModeAllowsAsk reports the pinned adapter modes that preserve ASK.
func BridgeModeAllowsAsk(vendor AgentVendor, modeID string) bool {
	switch vendor {
	case AgentVendor_AGENT_VENDOR_CLAUDE_CODE:
		return modeID == ClaudeAskModeID || modeID == ClaudeReadOnlyModeID
	case AgentVendor_AGENT_VENDOR_OPENAI_CODEX:
		return modeID == CodexAskModeID || modeID == CodexReadOnlyModeID
	default:
		return false
	}
}

// BridgeControlSignature authenticates the exact input JSON, including its ID.
// Each exec has its own signing key.
func BridgeControlSignature(key ed25519.PrivateKey, data []byte) string {
	return base64.RawURLEncoding.EncodeToString(ed25519.Sign(key, data))
}

func VerifyBridgeControlSignature(key ed25519.PublicKey, data []byte, signature string) bool {
	sig, err := base64.RawURLEncoding.DecodeString(signature)
	return err == nil && len(key) == ed25519.PublicKeySize && ed25519.Verify(key, data, sig)
}

// BridgeStartDigest binds the start file to the control plane's exec request.
func BridgeStartDigest(data []byte) string {
	digest := sha256.Sum256(data)
	return hex.EncodeToString(digest[:])
}
