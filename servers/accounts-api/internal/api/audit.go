// SPDX-License-Identifier: FSL-1.1-ALv2

package api

import (
	"context"
	"regexp"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/delinoio/mono/servers/accounts-api/internal/billing"
)

type AuditKind = billing.AuditKind
type auditEvent = billing.AuditEvent
type auditLog = billing.AuditLog

const (
	AuditBillingAccountCreated AuditKind = "billing_account_created"
	AuditBillingAccountRenamed AuditKind = "billing_account_renamed"
	AuditBillingAccountDeleted AuditKind = "billing_account_deleted"
	AuditInvitationCreated     AuditKind = "invitation_created"
	AuditInvitationRevoked               = billing.AuditInvitationRevoked
	AuditInvitationAccepted    AuditKind = "invitation_accepted"
	AuditMemberRoleChanged     AuditKind = "member_role_changed"
	AuditMemberRemoved         AuditKind = "member_removed"
	AuditOwnershipTransferred  AuditKind = "ownership_transferred"

	AuditSubscriptionStarted      AuditKind = "subscription_started"
	AuditSubscriptionCanceled     AuditKind = "subscription_canceled"
	AuditSubscriptionResumed      AuditKind = "subscription_resumed"
	AuditTopUpRequested           AuditKind = "top_up_requested"
	AuditAutoTopUpSettingsUpdated AuditKind = "auto_top_up_settings_updated"
	AuditAlertSettingsUpdated     AuditKind = "alert_settings_updated"

	AuditOrganizationLinked      AuditKind = "organization_linked"
	AuditOrganizationLinkRenamed AuditKind = "organization_link_renamed"
	AuditOrganizationUnlinked    AuditKind = "organization_unlinked"
)

// auditEmailPlaceholder replaces each email-shaped token of a name in the
// details of an audit event.
const auditEmailPlaceholder = "[redacted-email]"

// auditEmailToken matches a run of non-space characters that has at least one
// character before and after an `@`. It is wider than the invitation email
// rule on purpose: the retained audit record must not hold an address, so
// text around the address in the same token (for example a trailing comma or
// a bracket) goes with it, and so does an address whose domain has no dot.
var auditEmailToken = regexp.MustCompile(`\S+@\S+`)

// auditName returns name as the audit details of an event keep it: every
// email-shaped token is replaced with auditEmailPlaceholder, and the rest of
// the name is unchanged. A display name may hold an email address, but the
// retained audit details never do. The policy applies only to the audit
// details: the stored display name, the validation and the operational log
// records stay as they are. Rows that earlier releases stored are not
// rewritten.
func auditName(name string) string {
	return auditEmailToken.ReplaceAllString(name, auditEmailPlaceholder)
}

func (s *Service) recordAudit(ctx context.Context, tx pgx.Tx, audit *auditLog, at time.Time, ev auditEvent) error {
	return audit.Record(ctx, tx, at, ev)
}

func (s *Service) flushAudit(ctx context.Context, audit *auditLog) {
	audit.Flush(ctx, s.logger)
}
