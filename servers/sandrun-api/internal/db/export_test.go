// SPDX-License-Identifier: FSL-1.1-ALv2

package db

import "database/sql/driver"

// WrapMigrationConnector makes the migration connections use the connector
// that wrap returns. Tests use it to inject driver failures.
func (d *DB) WrapMigrationConnector(wrap func(driver.Connector) driver.Connector) {
	d.wrapMigrationConnector = wrap
}
