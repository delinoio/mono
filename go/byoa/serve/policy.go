// SPDX-License-Identifier: Apache-2.0

package serve

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/delinoio/mono/go/byoa/agent"
	byoav1 "github.com/delinoio/mono/protos/delino/byoa/v1"
)

// Policy is what the host application permits. No protocol message can change
// it.
type Policy struct {
	directories               []permittedDirectory
	autoApprove               bool
	allowCodexPersistentRules bool
}

type permittedDirectory struct {
	configured string
	resolved   string
}

type resolvedDirectory struct {
	canonical  string
	driverPath string
}

// NewPolicy resolves the permitted directories. Without a directory, no run
// can start.
func NewPolicy(directories []string, autoApprove bool) (Policy, error) {
	policy := Policy{autoApprove: autoApprove}
	for _, directory := range directories {
		resolved, err := resolveDirectory(directory)
		if err != nil {
			return Policy{}, fmt.Errorf("permitted directory: %w", err)
		}
		policy.directories = append(policy.directories, permittedDirectory{configured: directory, resolved: resolved.canonical})
	}
	return policy, nil
}

// WithCodexPersistentRules lets users approve permanent Codex command prefix rules.
func (p Policy) WithCodexPersistentRules() Policy {
	p.allowCodexPersistentRules = true
	return p
}

func resolveDirectory(path string) (resolvedDirectory, error) {
	if !filepath.IsAbs(path) {
		return resolvedDirectory{}, fmt.Errorf("the path is not absolute")
	}
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return resolvedDirectory{}, fmt.Errorf("the directory does not exist")
	}
	return resolveDirectoryTarget(resolved)
}

// request checks a run against the policy and returns the request for the
// driver.
func (p Policy) request(message *byoav1.StartRunRequest) (agent.RunRequest, error) {
	invalid := func(format string, args ...any) (agent.RunRequest, error) {
		return agent.RunRequest{}, agent.Errorf(byoav1.ErrorCode_ERROR_CODE_INVALID_REQUEST, format, args...)
	}
	request := agent.RunRequest{
		Prompt: message.GetPrompt(), SessionID: message.GetSessionId(), Model: message.GetModel(),
		AllowCodexPersistentRules: p.allowCodexPersistentRules,
	}
	if strings.TrimSpace(request.Prompt) == "" {
		return invalid("the prompt is empty")
	}
	if request.SessionID != "" && !agent.ValidSessionID(request.SessionID) {
		return invalid("the session ID is malformed")
	}
	if request.Model != "" && !agent.ValidIdentifier(request.Model) {
		return invalid("the model name is malformed")
	}
	directory, err := p.requestDirectory(message.GetWorkingDirectory(), resolveDirectory)
	if err != nil {
		return agent.RunRequest{}, err
	}
	request.Directory = directory
	switch message.GetPermissionMode() {
	case byoav1.PermissionMode_PERMISSION_MODE_ASK:
	case byoav1.PermissionMode_PERMISSION_MODE_AUTO_APPROVE:
		if !p.autoApprove {
			return agent.RunRequest{}, agent.Errorf(byoav1.ErrorCode_ERROR_CODE_AUTO_APPROVE_NOT_ALLOWED,
				"the host application does not permit automatic approval")
		}
		request.AutoApprove = true
	default:
		return invalid("the permission mode is missing")
	}
	return request, nil
}

func (p Policy) requestDirectory(path string, resolve func(string) (resolvedDirectory, error)) (string, error) {
	if !filepath.IsAbs(path) {
		return "", agent.Errorf(byoav1.ErrorCode_ERROR_CODE_INVALID_REQUEST, "working directory: the path is not absolute")
	}
	if len(p.directories) != 0 && p.allowsVolume(path) {
		resolved, err := resolve(path)
		for _, permitted := range p.directories {
			if err == nil {
				// Use the resolved tree to authorize a run, including through an alias.
				if containsDirectory(permitted.resolved, resolved.canonical) {
					return resolved.driverPath, nil
				}
			} else if containsDirectory(permitted.configured, path) || containsDirectory(permitted.resolved, path) {
				return "", agent.Errorf(byoav1.ErrorCode_ERROR_CODE_INVALID_REQUEST, "working directory: %s", err.Error())
			}
		}
	}
	return "", agent.Errorf(byoav1.ErrorCode_ERROR_CODE_DIRECTORY_NOT_ALLOWED,
		"the host application does not permit this working directory")
}

func (p Policy) allowsVolume(path string) bool {
	volume := directoryVolume(path)
	// Only Windows returns volumes. UNC and device volumes start with a backslash.
	if !strings.HasPrefix(volume, `\`) {
		return true
	}
	for _, permitted := range p.directories {
		if strings.EqualFold(volume, directoryVolume(permitted.configured)) ||
			strings.EqualFold(volume, directoryVolume(permitted.resolved)) {
			return true
		}
	}
	return false
}

func directoryVolume(path string) string {
	volume := filepath.VolumeName(path)
	// Go 1.26 reports only these device prefixes for UNC paths. Parse the
	// server and share as an ordinary UNC volume until Go 1.27 is the minimum.
	if strings.EqualFold(volume, `\\?\UNC`) || strings.EqualFold(volume, `\??\UNC`) {
		uncVolume := filepath.VolumeName(`\` + path[len(volume):])
		return volume + strings.TrimPrefix(uncVolume, `\`)
	}
	return volume
}

func containsDirectory(base, directory string) bool {
	separator := string(filepath.Separator)
	base = strings.TrimSuffix(filepath.Clean(base), separator)
	directory = strings.TrimSuffix(filepath.Clean(directory), separator)
	return directory == base || strings.HasPrefix(directory, base+separator)
}
