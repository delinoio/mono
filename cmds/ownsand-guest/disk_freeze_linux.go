// SPDX-License-Identifier: FSL-1.1-ALv2

package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	connectrpc "connectrpc.com/connect"
	"golang.org/x/sys/unix"

	"github.com/delinoio/mono/cmds/ownsand-agent/guestdisk"
	"github.com/delinoio/mono/cmds/ownsand-guest/guestlisten"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/protos/delino/ownsand/v1/ownsandv1connect"
)

// Linux FIFREEZE and FITHAW are _IOWR('X', 119/120, int) on the guest architectures.
const (
	freezeFilesystem = 0xc0045877
	thawFilesystem   = 0xc0045878
)

// guestDiskServer lives in init across guest helper restarts. A thaw records
// its generation even if the freeze has not arrived. An abandoned freeze can
// therefore never take effect after the agent has confirmed its rollback.
type guestDiskServer struct {
	mu         sync.Mutex
	generation uint64
	frozen     bool
	ioctl      func(uint) error
}

func (s *guestDiskServer) FreezeRootFilesystem(ctx context.Context, req *connectrpc.Request[ownsandv1.FreezeRootFilesystemRequest]) (*connectrpc.Response[ownsandv1.FreezeRootFilesystemResponse], error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	generation := req.Msg.GetGeneration()
	if generation <= s.generation || s.frozen {
		return nil, connectrpc.NewError(connectrpc.CodeFailedPrecondition, errors.New("root file system freeze generation is unavailable"))
	}
	s.generation = generation
	if err := s.ioctl(freezeFilesystem); err != nil {
		return nil, connectrpc.NewError(connectrpc.CodeInternal, fmt.Errorf("freeze root file system: %w", err))
	}
	s.frozen = true
	return connectrpc.NewResponse(&ownsandv1.FreezeRootFilesystemResponse{}), nil
}

func (s *guestDiskServer) ThawRootFilesystem(_ context.Context, req *connectrpc.Request[ownsandv1.ThawRootFilesystemRequest]) (*connectrpc.Response[ownsandv1.ThawRootFilesystemResponse], error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	generation := req.Msg.GetGeneration()
	if s.frozen && generation == s.generation {
		if err := s.ioctl(thawFilesystem); err != nil {
			return nil, connectrpc.NewError(connectrpc.CodeInternal, fmt.Errorf("thaw root file system: %w", err))
		}
		s.frozen = false
	}
	if s.frozen && generation > s.generation {
		return nil, connectrpc.NewError(connectrpc.CodeFailedPrecondition, errors.New("a different root file system freeze is active"))
	}
	s.generation = max(s.generation, generation)
	return connectrpc.NewResponse(&ownsandv1.ThawRootFilesystemResponse{}), nil
}

func startGuestDiskServer(cmdline string) error {
	if !slices.Contains(strings.Fields(cmdline), guestdisk.BootFlag) {
		return nil
	}
	// Keep the open root descriptor for the lifetime of init. Neither RPC
	// opens or writes files on the frozen file system.
	fd, err := unix.Open("/", unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return err
	}
	l, err := guestlisten.Listen(fmt.Sprintf("vsock://:%d", guestdisk.Port))
	if err != nil {
		unix.Close(fd)
		return err
	}
	_, handler := ownsandv1connect.NewGuestDiskServiceHandler(&guestDiskServer{ioctl: func(request uint) error {
		return unix.IoctlSetInt(fd, request, 0)
	}}, connectrpc.WithReadMaxBytes(1024))
	server := &http.Server{Handler: handler, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 5 * time.Second}
	go func() {
		if err := server.Serve(l); err != nil {
			slog.Error("guest disk control listener ended", "error", err)
		}
	}()
	return nil
}
