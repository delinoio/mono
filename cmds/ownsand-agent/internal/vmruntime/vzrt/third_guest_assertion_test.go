// SPDX-License-Identifier: FSL-1.1-ALv2

package vzrt_test

import (
	"errors"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/sandboxes"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

const macOSGuestLimitMessage = "two macOS guests are already running"

func isMacOSGuestLimitError(entry *ownsandv1.SandboxStateEntry, err error) bool {
	var commandErr *sandboxes.CommandError
	return entry == nil && errors.As(err, &commandErr) &&
		commandErr.Code == ownsandv1.ErrorCode_ERROR_CODE_RESOURCE_EXHAUSTED &&
		commandErr.Message == macOSGuestLimitMessage
}
