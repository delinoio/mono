// SPDX-License-Identifier: FSL-1.1-ALv2

package api

import "github.com/delinoio/mono/servers/ownsand-api/internal/hub"

// InitialAgentUpdateEvaluatedForTest reports whether a reconciled channel
// completed the evaluation of its update policy.
func InitialAgentUpdateEvaluatedForTest(conn *hub.Conn) bool {
	return conn.Value(initialUpdateEvaluatedKey{}) != nil
}
