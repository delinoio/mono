// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build !linux

package main

import (
	"log/slog"
	"net"

	"github.com/delinoio/mono/cmds/ownsand-guest/guestlisten"
)

func isInit() bool { return false }

func runInit([]string) int { return 1 }

func listenGuest(spec string) (net.Listener, error) { return guestlisten.Listen(spec) }

func startTunnel(*slog.Logger) (<-chan error, error) { return nil, nil }
