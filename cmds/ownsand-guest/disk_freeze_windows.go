// SPDX-License-Identifier: FSL-1.1-ALv2

package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"connectrpc.com/connect"
	"github.com/Microsoft/go-winio"
	"golang.org/x/sys/windows"

	"github.com/delinoio/mono/cmds/ownsand-agent/guestdisk"
	"github.com/delinoio/mono/cmds/ownsand-guest/guestlisten"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/protos/delino/ownsand/v1/ownsandv1connect"
)

// A separate host-only listener allows thaw without starting a process,
// writing an exec record, or opening a file on a frozen volume.
func serveWindowsDisk() func() {
	l, err := guestlisten.Listen("hvsock://" + winio.VsockServiceID(guestdisk.Port).String())
	if err != nil {
		slog.Error("guest disk control listener failed", "error", err)
		return func() {}
	}
	_, h := ownsandv1connect.NewGuestDiskServiceHandler(&windowsDiskServer{run: runVSS}, connect.WithReadMaxBytes(1024))
	server := &http.Server{Handler: h, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 5 * time.Second}
	go func() {
		if err := server.Serve(l); !errors.Is(err, http.ErrServerClosed) {
			slog.Error("guest disk control listener ended", "error", err)
		}
	}()
	return func() { _ = server.Close() }
}

func fixedVolumes(api volumeAPI) ([]string, error) {
	e := api.enumerate()
	defer e.close()
	var volumes []string
	for {
		name, err := e.next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
		paths, err := api.mountPaths(name)
		if err != nil {
			return nil, err
		}
		// A snapshot needs a complete inventory, even when an earlier
		// mount of this volume was already identified as fixed.
		fixed := false
		for _, path := range paths {
			switch api.driveType(path) {
			case windows.DRIVE_UNKNOWN, windows.DRIVE_NO_ROOT_DIR:
				return nil, fmt.Errorf("cannot classify mounted volume at %q", path)
			case driveTypeFixed:
				fixed = true
			}
		}
		if fixed {
			volumes = append(volumes, name)
		}
	}
	if len(volumes) == 0 {
		return nil, errors.New("no mounted fixed volume")
	}
	return volumes, nil
}

type windowsDiskServer struct {
	mu         sync.Mutex
	generation uint64
	active     *volumeHold
	run        func(*volumeHold) error
}

type volumeHold struct {
	frozen  chan struct{}
	release chan struct{}
	done    chan struct{}
	once    sync.Once
	err     error
}

func (h *volumeHold) thaw() { h.once.Do(func() { close(h.release) }) }

// Only the VSS CommitSnapshots callback can signal frozen. It must not
// perform disk I/O, including logging, while Windows holds writes.
func (h *volumeHold) commit() {
	close(h.frozen)
	select {
	case <-h.release:
	case <-time.After(guestdisk.WindowsHold):
	}
}

func (s *windowsDiskServer) FreezeRootFilesystem(ctx context.Context, req *connect.Request[ownsandv1.FreezeRootFilesystemRequest]) (*connect.Response[ownsandv1.FreezeRootFilesystemResponse], error) {
	s.mu.Lock()
	generation := req.Msg.GetGeneration()
	if generation <= s.generation || s.active != nil {
		s.mu.Unlock()
		return nil, connect.NewError(connect.CodeFailedPrecondition, errors.New("disk freeze generation unavailable"))
	}
	h := &volumeHold{frozen: make(chan struct{}), release: make(chan struct{}), done: make(chan struct{})}
	s.generation, s.active = generation, h
	s.mu.Unlock()
	go func() {
		defer close(h.done)
		h.err = s.run(h)
	}()
	select {
	case <-ctx.Done():
		h.thaw()
		return nil, ctx.Err()
	case <-h.done:
		return nil, connect.NewError(connect.CodeInternal, fmt.Errorf("VSS did not hold writes: %w", h.err))
	case <-h.frozen:
		return connect.NewResponse(&ownsandv1.FreezeRootFilesystemResponse{}), nil
	}
}

func (s *windowsDiskServer) ThawRootFilesystem(ctx context.Context, req *connect.Request[ownsandv1.ThawRootFilesystemRequest]) (*connect.Response[ownsandv1.ThawRootFilesystemResponse], error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	generation := req.Msg.GetGeneration()
	if h := s.active; h != nil {
		if generation > s.generation {
			return nil, connect.NewError(connect.CodeFailedPrecondition, errors.New("a different disk freeze is active"))
		}
		if generation == s.generation {
			h.thaw()
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-h.done:
				s.active = nil
			}
		}
	}
	s.generation = max(s.generation, generation)
	return connect.NewResponse(&ownsandv1.ThawRootFilesystemResponse{}), nil
}
