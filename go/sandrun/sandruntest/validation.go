// SPDX-License-Identifier: Apache-2.0

package sandruntest

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"connectrpc.com/connect"

	"github.com/delinoio/mono/go/uuidv7"
)

// Name limits of sandrun-api.
const (
	maxOrganizationNameLength  = 100
	maxAPIKeyNameLength        = 64
	maxRunnerProfileNameLength = 40
)

// runnerProfileNamePattern and maxRunnerProfileNameLength repeat the sandrun-api
// runner profile name rule because this Apache-2.0 package cannot import the
// FSL-1.1-ALv2 server package. Remove the copy if the rule moves to a shared
// Apache-2.0 package.
var runnerProfileNamePattern = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)

// validateRunnerProfileName applies the runner profile name rule of
// sandrun-api: lowercase kebab-case, 1 to 40 characters.
func validateRunnerProfileName(name string) error {
	// The pattern accepts only ASCII, so the byte length is the character count.
	if len(name) > maxRunnerProfileNameLength || !runnerProfileNamePattern.MatchString(name) {
		return connect.NewError(connect.CodeInvalidArgument, fmt.Errorf("invalid name: must be lowercase kebab-case, 1 to %d characters", maxRunnerProfileNameLength))
	}
	return nil
}

// validateDisplayName applies the display name rules of sandrun-api: 1 to
// maxChars characters of valid UTF-8, not only white space, without C0, DEL or
// C1 control characters. It does not trim the name.
func validateDisplayName(field, name string, maxChars int) error {
	invalid := func(format string, args ...any) error {
		return connect.NewError(connect.CodeInvalidArgument, fmt.Errorf("invalid "+field+": "+format, args...))
	}
	if strings.TrimSpace(name) == "" {
		return invalid("is required")
	}
	if !utf8.ValidString(name) {
		return invalid("must be valid UTF-8")
	}
	if utf8.RuneCountInString(name) > maxChars {
		return invalid("must be at most %d characters", maxChars)
	}
	if strings.ContainsFunc(name, unicode.IsControl) {
		return invalid("must not contain control characters")
	}
	return nil
}

// validateMembershipTargetUserID rejects a member user ID that sandrun-api
// rejects before it looks up the membership: empty or containing NUL.
func validateMembershipTargetUserID(userID string) error {
	if userID == "" {
		return connect.NewError(connect.CodeInvalidArgument, errors.New("invalid user_id: is required"))
	}
	if strings.IndexByte(userID, 0) >= 0 {
		return connect.NewError(connect.CodeInvalidArgument, errors.New("invalid user_id: must not contain NUL"))
	}
	return nil
}

func definedListEnum[T ~int32](field, enum string, value T, names map[int32]string) error {
	if _, ok := names[int32(value)]; !ok {
		return connect.NewError(connect.CodeInvalidArgument, fmt.Errorf("invalid %s: must be a defined %s value", field, enum))
	}
	return nil
}

// listStates validates explicit states and returns the states to match. An
// empty result allows every state.
func listStates[T ~int32](states, open []T, includeEnded bool, enum string, names map[int32]string) ([]T, error) {
	if len(states) > 0 {
		for _, state := range states {
			if err := definedListEnum("states", enum, state, names); err != nil {
				return nil, err
			}
		}
		return states, nil
	}
	if includeEnded {
		return nil, nil
	}
	return open, nil
}

func normalizeListProfileID(value string) (string, error) {
	if value == "" {
		return "", nil
	}
	return normalizeRunnerProfileID(value)
}

// requireRunnerProfileID applies the sandrun-api rules to a required runner
// profile ID and returns its lowercase canonical form.
func requireRunnerProfileID(value string) (string, error) {
	if value == "" {
		return "", connect.NewError(connect.CodeInvalidArgument, errors.New("invalid runner_profile_id: is required"))
	}
	return normalizeRunnerProfileID(value)
}

func normalizeRunnerProfileID(value string) (string, error) {
	id, err := uuidv7.Parse(value)
	if err != nil {
		return "", connect.NewError(connect.CodeInvalidArgument, errors.New("invalid runner_profile_id: must be a UUID v7"))
	}
	return id.String(), nil
}
