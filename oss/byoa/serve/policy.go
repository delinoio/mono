// SPDX-License-Identifier: Apache-2.0

package serve

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/delinoio/mono/oss/byoa/agent"
	byoav1 "github.com/delinoio/mono/protos/delino/byoa/v1"
)

// Policy is what the host application permits. No protocol message can change
// it.
type Policy struct {
	directories []string
	autoApprove bool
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
		policy.directories = append(policy.directories, resolved)
	}
	return policy, nil
}

func resolveDirectory(path string) (string, error) {
	if !filepath.IsAbs(path) {
		return "", fmt.Errorf("the path is not absolute")
	}
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", fmt.Errorf("the directory does not exist")
	}
	info, err := os.Stat(resolved)
	if err != nil || !info.IsDir() {
		return "", fmt.Errorf("the path is not a directory")
	}
	return resolved, nil
}

// request checks a run against the policy and returns the request for the
// driver.
func (p Policy) request(message *byoav1.StartRunRequest) (agent.RunRequest, error) {
	invalid := func(format string, args ...any) (agent.RunRequest, error) {
		return agent.RunRequest{}, agent.Errorf(byoav1.ErrorCode_ERROR_CODE_INVALID_REQUEST, format, args...)
	}
	request := agent.RunRequest{
		Prompt: message.GetPrompt(), SessionID: message.GetSessionId(), Model: message.GetModel(),
	}
	if strings.TrimSpace(request.Prompt) == "" {
		return invalid("the prompt is empty")
	}
	if request.SessionID != "" && !agent.ValidIdentifier(request.SessionID) {
		return invalid("the session ID is malformed")
	}
	if request.Model != "" && !agent.ValidIdentifier(request.Model) {
		return invalid("the model name is malformed")
	}
	directory, err := resolveDirectory(message.GetWorkingDirectory())
	if err != nil {
		return invalid("working directory: %s", err.Error())
	}
	request.Directory = directory
	if !p.allows(directory) {
		return agent.RunRequest{}, agent.Errorf(byoav1.ErrorCode_ERROR_CODE_DIRECTORY_NOT_ALLOWED,
			"the host application does not permit this working directory")
	}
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

func (p Policy) allows(directory string) bool {
	for _, permitted := range p.directories {
		relative, err := filepath.Rel(permitted, directory)
		if err == nil && relative != ".." && !strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
			return true
		}
	}
	return false
}
