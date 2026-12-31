// SPDX-License-Identifier: FSL-1.1-ALv2

package agent

import (
	"fmt"
	"testing"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/update"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

func TestUpdateInvalidationCommandCodes(t *testing.T) {
	t.Parallel()
	for _, err := range []error{update.ErrSuperseded, update.ErrRemovalAborted} {
		detail := errorDetail(updateCommandError(err))
		if detail.GetCode() != ownsandv1.ErrorCode_ERROR_CODE_ABORTED || detail.GetMessage() != err.Error() {
			t.Errorf("%v mapped to %v, want ABORTED with the original message", err, detail)
		}
	}
}

func TestWrappedUpdateCommandErrorsKeepSafeDetails(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		err  error
		code ownsandv1.ErrorCode
	}{
		{update.ErrInstalling, ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION},
		{update.ErrRunningRevoked, ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION},
		{update.ErrRemoving, ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION},
		{update.ErrSuperseded, ownsandv1.ErrorCode_ERROR_CODE_ABORTED},
		{update.ErrRemovalAborted, ownsandv1.ErrorCode_ERROR_CODE_ABORTED},
		{update.ErrRevoked, ownsandv1.ErrorCode_ERROR_CODE_INTERNAL},
		{update.ErrHashMismatch, ownsandv1.ErrorCode_ERROR_CODE_INTERNAL},
		{update.ErrBadSignature, ownsandv1.ErrorCode_ERROR_CODE_INTERNAL},
		{update.ErrManifestNoSequence, ownsandv1.ErrorCode_ERROR_CODE_INTERNAL},
		{update.ErrManifestRollback, ownsandv1.ErrorCode_ERROR_CODE_INTERNAL},
		{update.ErrNoArtifact, ownsandv1.ErrorCode_ERROR_CODE_INTERNAL},
	} {
		wrapped := fmt.Errorf("https://example.invalid/?token=fixture-secret: %w", tc.err)
		if detail := errorDetail(updateCommandError(wrapped)); detail.GetCode() != tc.code || detail.GetMessage() != tc.err.Error() {
			t.Errorf("update error %v mapped to %v, want %v with the sentinel message", tc.err, detail, tc.code)
		}
	}
}
