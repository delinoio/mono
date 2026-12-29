// SPDX-License-Identifier: FSL-1.1-ALv2

package polar

import (
	"strings"
	"time"
)

// Metadata is the `metadata` object of a Polar entity. accounts-api writes
// only string values. Polar copies the metadata of a checkout to its order
// and its subscription.
type Metadata map[string]string

// Metadata keys that accounts-api writes.
const (
	// MetadataBillingAccountID holds the billing account ID on customers,
	// checkouts and top-up orders.
	MetadataBillingAccountID = "billing_account_id"
	// MetadataTopUpID holds the top-up ID on the order of a top-up, so the
	// paid order can be matched to the top-up.
	MetadataTopUpID = "top_up_id"
)

// MetadataString returns the string value of key in metadata, or "".
func MetadataString(data map[string]any, key string) string {
	value, _ := data[key].(string)
	return value
}

// OrderStatus is the status of an order.
type OrderStatus string

const (
	OrderStatusDraft             OrderStatus = "draft"
	OrderStatusPending           OrderStatus = "pending"
	OrderStatusPaid              OrderStatus = "paid"
	OrderStatusRefunded          OrderStatus = "refunded"
	OrderStatusPartiallyRefunded OrderStatus = "partially_refunded"
	OrderStatusVoid              OrderStatus = "void"
)

// BillingReason says why Polar created an order.
type BillingReason string

const (
	// BillingReasonPurchase is a one-time purchase, such as a top-up.
	BillingReasonPurchase BillingReason = "purchase"
	// BillingReasonSubscriptionCreate is the first payment of a subscription.
	BillingReasonSubscriptionCreate BillingReason = "subscription_create"
	// BillingReasonSubscriptionCycle is a renewal.
	BillingReasonSubscriptionCycle BillingReason = "subscription_cycle"
	// BillingReasonSubscriptionUpdate is the payment of an immediate change
	// of a subscription. It is not a renewal.
	BillingReasonSubscriptionUpdate BillingReason = "subscription_update"
)

// Order is the part of a Polar order that accounts-api reads
// (https://polar.sh/docs/features/orders). Amounts are in the smallest unit of
// the currency, which is cents for USD.
type Order struct {
	ID            string        `json:"id"`
	Status        OrderStatus   `json:"status"`
	BillingReason BillingReason `json:"billing_reason"`
	// NetAmount is the amount after discounts and before tax. It is a pointer
	// so that an omitted amount stays distinguishable from a free order.
	NetAmount      *int64         `json:"net_amount"`
	TaxAmount      int64          `json:"tax_amount"`
	Currency       string         `json:"currency"`
	CustomerID     string         `json:"customer_id"`
	ProductID      string         `json:"product_id"`
	SubscriptionID string         `json:"subscription_id"`
	CheckoutID     string         `json:"checkout_id"`
	Metadata       map[string]any `json:"metadata"`
	// Subscription is a snapshot of the subscription of the order at the time
	// of the answer or the event.
	Subscription *Subscription `json:"subscription"`
	CreatedAt    time.Time     `json:"created_at"`
	ModifiedAt   *time.Time    `json:"modified_at"`
}

// PeriodEnd returns the end of the billing period that the order pays for, or
// nil when the order names none.
func (o Order) PeriodEnd() *time.Time {
	if o.Subscription == nil {
		return nil
	}
	return o.Subscription.CurrentPeriodEnd
}

// SubscriptionStatus is the status of a Polar subscription.
type SubscriptionStatus string

const (
	SubscriptionStatusIncomplete        SubscriptionStatus = "incomplete"
	SubscriptionStatusIncompleteExpired SubscriptionStatus = "incomplete_expired"
	SubscriptionStatusTrialing          SubscriptionStatus = "trialing"
	SubscriptionStatusActive            SubscriptionStatus = "active"
	SubscriptionStatusPastDue           SubscriptionStatus = "past_due"
	SubscriptionStatusCanceled          SubscriptionStatus = "canceled"
	SubscriptionStatusUnpaid            SubscriptionStatus = "unpaid"
	SubscriptionStatusPaused            SubscriptionStatus = "paused"
	SubscriptionStatusTrialEnded        SubscriptionStatus = "trial_ended"
)

// Subscription is the part of a Polar subscription that accounts-api reads
// (https://polar.sh/docs/features/subscriptions/introduction).
type Subscription struct {
	ID         string             `json:"id"`
	Status     SubscriptionStatus `json:"status"`
	CustomerID string             `json:"customer_id"`
	ProductID  string             `json:"product_id"`
	// CheckoutID is the checkout that created the subscription.
	CheckoutID       string         `json:"checkout_id"`
	Metadata         map[string]any `json:"metadata"`
	CurrentPeriodEnd *time.Time     `json:"current_period_end"`
	// CancelAtPeriodEnd reports a scheduled cancellation. The status stays
	// `active` until the period ends, also in a `subscription.canceled` event.
	CancelAtPeriodEnd bool       `json:"cancel_at_period_end"`
	EndsAt            *time.Time `json:"ends_at"`
	EndedAt           *time.Time `json:"ended_at"`
	// PastDueAt is when the payment of a renewal failed first. It stays the
	// same while Polar retries the payment.
	PastDueAt  *time.Time `json:"past_due_at"`
	CreatedAt  time.Time  `json:"created_at"`
	ModifiedAt *time.Time `json:"modified_at"`
}

// UpdateTime returns the time of the last change of the subscription. Polar
// sends no modification time for a subscription that did not change since its
// creation. The zero time means that the entity names no time.
func (s Subscription) UpdateTime() time.Time {
	if s.ModifiedAt != nil && !s.ModifiedAt.IsZero() {
		return *s.ModifiedAt
	}
	return s.CreatedAt
}

// CheckoutStatus is the status of a checkout session.
type CheckoutStatus string

const (
	CheckoutStatusOpen    CheckoutStatus = "open"
	CheckoutStatusExpired CheckoutStatus = "expired"
	// CheckoutStatusConfirmed: the customer submitted the payment, and Polar
	// waits for its result.
	CheckoutStatusConfirmed CheckoutStatus = "confirmed"
	CheckoutStatusSucceeded CheckoutStatus = "succeeded"
	CheckoutStatusFailed    CheckoutStatus = "failed"
)

// Checkout is the part of a checkout session that accounts-api reads
// (https://polar.sh/docs/features/checkout/session).
type Checkout struct {
	ID     string         `json:"id"`
	Status CheckoutStatus `json:"status"`
	// URL is the hosted checkout page. Everyone who has it can pay the
	// checkout, so never log it.
	URL        string    `json:"url"`
	CustomerID string    `json:"customer_id"`
	ExpiresAt  time.Time `json:"expires_at"`
}

// Payable reports whether the customer can still pay the checkout at now.
func (c Checkout) Payable(now time.Time) bool {
	return c.ID != "" && c.URL != "" && c.Status == CheckoutStatusOpen && now.Before(c.ExpiresAt)
}

// Customer is the part of a Polar customer that accounts-api reads.
type Customer struct {
	ID         string `json:"id"`
	ExternalID string `json:"external_id"`
}

// Refund is the part of a refund that accounts-api reads
// (https://polar.sh/docs/features/refunds). Amount excludes the tax.
type Refund struct {
	ID         string       `json:"id"`
	Status     RefundStatus `json:"status"`
	Amount     int64        `json:"amount"`
	OrderID    string       `json:"order_id"`
	CreatedAt  time.Time    `json:"created_at"`
	ModifiedAt *time.Time   `json:"modified_at"`
}

// UpdatedAt is the provider time of the refund state, or the webhook time
// when the payload omits both entity timestamps.
func (r Refund) UpdatedAt(eventTime time.Time) time.Time {
	if r.ModifiedAt != nil && !r.ModifiedAt.IsZero() {
		return *r.ModifiedAt
	}
	if !r.CreatedAt.IsZero() {
		return r.CreatedAt
	}
	return eventTime
}

// RefundStatus is the status of a refund.
type RefundStatus string

const (
	RefundStatusPending   RefundStatus = "pending"
	RefundStatusSucceeded RefundStatus = "succeeded"
	RefundStatusFailed    RefundStatus = "failed"
	RefundStatusCanceled  RefundStatus = "canceled"
)

// Dispute is the part of a dispute that accounts-api reads
// (https://polar.sh/docs/features/disputes). Amount excludes the tax.
type Dispute struct {
	ID      string        `json:"id"`
	Status  DisputeStatus `json:"status"`
	Amount  int64         `json:"amount"`
	OrderID string        `json:"order_id"`
}

// DisputeStatus is the status of a dispute.
type DisputeStatus string

const (
	// DisputeStatusEarlyWarning: a card network warned that a dispute may
	// follow. No money moved.
	DisputeStatusEarlyWarning DisputeStatus = "early_warning"
	// DisputeStatusPrevented: Polar refunded the order before the dispute was
	// filed. The refund has its own events.
	DisputeStatusPrevented     DisputeStatus = "prevented"
	DisputeStatusNeedsResponse DisputeStatus = "needs_response"
	DisputeStatusUnderReview   DisputeStatus = "under_review"
	DisputeStatusWon           DisputeStatus = "won"
	DisputeStatusLost          DisputeStatus = "lost"
)

// AdjustmentAction is what an adjustment does to the credit of a purchase.
// The database stores the values, so they never change.
type AdjustmentAction string

const (
	AdjustmentRefund     AdjustmentAction = "refund"
	AdjustmentChargeback AdjustmentAction = "chargeback"
	// AdjustmentChargebackReverse restores a chargeback that was decided for
	// the seller.
	AdjustmentChargebackReverse AdjustmentAction = "chargeback_reverse"
)

// Adjustment is a completed refund, a dispute or a won dispute of an order.
type Adjustment struct {
	// ID identifies the adjustment. It is the ID of the refund or dispute.
	// The reversal of a dispute has its own ID, because it is an adjustment in
	// addition to the chargeback of the same dispute.
	ID      string
	Action  AdjustmentAction
	OrderID string
	// AmountCents excludes the tax.
	AmountCents int64
}

// Adjustment returns the adjustment of the refund. ok is false until the
// refund succeeded.
func (r Refund) Adjustment() (adj Adjustment, ok bool) {
	return Adjustment{ID: r.ID, Action: AdjustmentRefund, OrderID: r.OrderID, AmountCents: r.Amount},
		r.Status == RefundStatusSucceeded
}

// ReversalIDSuffix ends the adjustment ID of the reversal of a dispute. The
// part before it is the ID of the dispute, which is also the adjustment ID of
// its chargeback.
const ReversalIDSuffix = "/won"

// ChargebackIDOfReversal returns the adjustment ID of the chargeback that the
// reversal with the given adjustment ID reverses. ok is false for an ID that
// is not the ID of a dispute reversal, such as one that an earlier release
// stored.
func ChargebackIDOfReversal(reversalID string) (chargebackID string, ok bool) {
	chargebackID, ok = strings.CutSuffix(reversalID, ReversalIDSuffix)
	return chargebackID, ok && chargebackID != ""
}

// Adjustment returns the adjustment of the dispute. The bank pulls the money
// back when the dispute opens, so an open dispute is a chargeback already, and
// a lost one is the same chargeback. ok is false for a dispute that moved no
// money.
func (d Dispute) Adjustment() (adj Adjustment, ok bool) {
	adj = Adjustment{ID: d.ID, Action: AdjustmentChargeback, OrderID: d.OrderID, AmountCents: d.Amount}
	switch d.Status {
	case DisputeStatusNeedsResponse, DisputeStatusUnderReview, DisputeStatusLost:
		return adj, true
	case DisputeStatusWon:
		adj.ID += ReversalIDSuffix
		adj.Action = AdjustmentChargebackReverse
		return adj, true
	default:
		return adj, false
	}
}

// Open reports whether the dispute waits for its decision.
func (d Dispute) Open() bool {
	return d.Status == DisputeStatusNeedsResponse || d.Status == DisputeStatusUnderReview
}
