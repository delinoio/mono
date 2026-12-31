// SPDX-License-Identifier: Apache-2.0

// Command delino-gateway runs a gateway or manages an installation over Connect.
package main

import "github.com/delinoio/mono/cmds/delino-gateway/operator"

var version = "dev"

func main() {
	operator.Main(version)
}
