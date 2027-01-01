// SPDX-License-Identifier: FSL-1.1-ALv2

package api

import (
	"context"
	"errors"
	"log/slog"

	"connectrpc.com/connect"

	"github.com/delinoio/mono/servers/internal/connectcode"
	"github.com/delinoio/mono/servers/internal/productaccess"
)

type directoryOperation string

const (
	directoryOperationCheck        directoryOperation = "check"
	directoryOperationCheckService directoryOperation = "check_service"
	directoryOperationList         directoryOperation = "list"
	directoryOperationMembership   directoryOperation = "membership"
	directoryOperationActivate     directoryOperation = "activate"
)

type directoryOutcome string

const (
	directoryOutcomeDenied      directoryOutcome = "denied"
	directoryOutcomeUnavailable directoryOutcome = "unavailable"
)

// ObserveDirectory wraps directory so each failed check writes one
// ownsand_directory_check_failed warning with a bounded operation, outcome and
// failure code. A successful check writes no record, and a check whose call
// context has ended writes no record.
func ObserveDirectory(directory Directory, logger *slog.Logger) Directory {
	if directory == nil {
		return nil
	}
	return &observedDirectory{next: directory, logger: logger}
}

type observedDirectory struct {
	next   Directory
	logger *slog.Logger
}

func (d *observedDirectory) Check(ctx context.Context, user, org string) (productaccess.Grant, error) {
	grant, err := d.next.Check(ctx, user, org)
	d.observe(ctx, directoryOperationCheck, org, err)
	return grant, err
}

func (d *observedDirectory) CheckService(ctx context.Context, org, clientID string) error {
	err := d.next.CheckService(ctx, org, clientID)
	d.observe(ctx, directoryOperationCheckService, org, err)
	return err
}

func (d *observedDirectory) List(ctx context.Context, user string, size int32, token string) ([]productaccess.Grant, string, error) {
	grants, next, err := d.next.List(ctx, user, size, token)
	d.observe(ctx, directoryOperationList, "", err)
	return grants, next, err
}

func (d *observedDirectory) Membership(ctx context.Context, user, org string) (productaccess.Membership, error) {
	membership, err := d.next.Membership(ctx, user, org)
	d.observe(ctx, directoryOperationMembership, org, err)
	return membership, err
}

func (d *observedDirectory) Activate(ctx context.Context, org, member string) error {
	err := d.next.Activate(ctx, org, member)
	d.observe(ctx, directoryOperationActivate, org, err)
	return err
}

func (d *observedDirectory) observe(ctx context.Context, operation directoryOperation, org string, err error) {
	if err == nil || ctx.Err() != nil {
		return
	}
	var outcome directoryOutcome
	switch {
	case errors.Is(err, productaccess.ErrDenied):
		outcome = directoryOutcomeDenied
	case errors.Is(err, productaccess.ErrUnavailable):
		outcome = directoryOutcomeUnavailable
	default:
		return
	}
	d.logger.WarnContext(ctx, "ownsand_directory_check_failed",
		slog.String("operation", string(operation)),
		slog.String("organization_id", org),
		slog.String("outcome", string(outcome)),
		slog.String("code", string(directoryFailureCode(err))))
}

// directoryAccessError keeps the directory failure classification while
// OwnSand returns its fixed response error.
type directoryAccessError struct {
	response error
	failure  error
}

func (err *directoryAccessError) Error() string { return err.response.Error() }

func (err *directoryAccessError) Unwrap() error { return err.response }

// directoryFailureCode returns the bounded failure code of a directory error.
func directoryFailureCode(err error) productaccess.Code {
	failure := err
	var mapped *directoryAccessError
	mappedError := errors.As(err, &mapped)
	if mappedError {
		failure = mapped.failure
	}
	if code, ok := productaccess.CodeOf(failure); ok {
		return code
	}
	if code := connectcode.Of(failure); code != connect.CodeUnknown {
		return productaccess.Code(code.String())
	}
	if mappedError {
		if code := connectcode.Of(mapped.response); code != connect.CodeUnknown {
			return productaccess.Code(code.String())
		}
	}
	return productaccess.CodeUnknown
}
