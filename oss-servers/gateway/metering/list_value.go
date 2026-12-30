// SPDX-License-Identifier: Apache-2.0

package metering

// ListValue returns the value of the recorded use at the list rates of the
// model. The charge that a provider reports, for example zero for a
// subscription, does not change it. It reports false without usable rates or
// quantities.
func (r Record) ListValue() (int64, bool) {
	value, known := r.MicroUSD, r.Basis != Unknown
	if r.Basis == Reported {
		u := r.Usage
		u.ChargeUSD = ""
		value, known = Cost(u, r.Price)
		known = known && (u.Tokens() > 0 || u.Images+u.AudioMS+u.VideoMS > 0)
	}
	if !known || value > 0 {
		return value, known
	}
	// A positive base token rate can produce a value that rounds to zero.
	for _, rate := range []string{r.Price.InputUSD, r.Price.OutputUSD} {
		if parsed, ok := amount(rate); ok && parsed.Sign() > 0 {
			return value, true
		}
	}
	return value, false
}
