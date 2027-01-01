// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build !darwin && !windows

package management

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"os"
)

func listen(context.Context, string, os.FileInfo, *slog.Logger) (net.Listener, error) {
	return nil, errors.New("desktop integration requires macOS or Windows")
}
func authorized(net.Conn, string) bool { return false }
