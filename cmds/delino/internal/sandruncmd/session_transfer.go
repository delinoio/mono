// SPDX-License-Identifier: Apache-2.0

package sandruncmd

import (
	"context"
	"fmt"
	"path/filepath"
	"strconv"

	"github.com/delinoio/mono/cmds/delino/internal/syncpath"
	"github.com/delinoio/mono/cmds/delino/internal/term"
	"github.com/delinoio/mono/go/sandrun"
)

// Transfers.

func (a *app) progress(prefix string) func(sandrun.TransferProgress) {
	if a.fmt == FormatJSON {
		return nil
	}
	last := sandrun.TransferPhase(0)
	return func(p sandrun.TransferProgress) {
		if p.Phase != last && p.Phase != sandrun.TransferDone {
			last = p.Phase
			fmt.Fprintf(a.env.Stderr, "%s: %s\n", prefix, p.Phase)
		}
	}
}

func (a *app) sessionSync(ctx context.Context, name string, args []string) error {
	fs := a.newFlags(name)
	force := fs.Bool("force", false, "remove the sync lock that a stopped sync left behind")
	rest, err := a.parse(fs, args)
	if err != nil {
		return err
	}
	if len(rest) < 1 || len(rest) > 2 {
		return usageErr("usage: %s", commandUsage(name))
	}
	var dir string
	if len(rest) == 2 {
		dir = rest[1]
	}
	if !filepath.IsAbs(dir) {
		wd, err := a.env.Getwd()
		if err != nil {
			return err
		}
		dir = syncpath.FromWorkDir(wd, dir)
	}
	org, c, err := a.orgSetup()
	if err != nil {
		return err
	}
	res, err := c.Sync(ctx, sandrun.SyncParams{OrganizationID: org, DevSessionID: rest[0], LocalDir: dir, Force: *force, Progress: a.progress("sync")})
	if err != nil {
		return err
	}
	if a.fmt == FormatJSON {
		return writeJSON(a.env.Stdout, res)
	}
	for _, w := range res.Warnings {
		a.warnf("%s", w)
	}
	for _, s := range res.Submodules {
		a.warnf("skipped the submodule or nested repository %s", s)
	}
	_, err = fmt.Fprintf(a.env.Stdout, "Uploaded %d, deleted %d and skipped %d files; sent %s bytes.\n", res.Uploaded, res.Deleted, res.Skipped, strconv.FormatInt(res.BytesSent, 10))
	return err
}

func (a *app) sessionDownload(ctx context.Context, name string, args []string) error {
	fs := a.newFlags(name)
	rest, err := a.positional(fs, args)
	if err != nil {
		return err
	}
	local := rest[2]
	if local == "" {
		return usageErr("local-path must not be empty")
	}
	if !filepath.IsAbs(local) {
		wd, err := a.env.Getwd()
		if err != nil {
			return err
		}
		local = syncpath.FromWorkDir(wd, local)
	}
	org, c, err := a.orgSetup()
	if err != nil {
		return err
	}
	res, err := c.Download(ctx, sandrun.DownloadParams{OrganizationID: org, DevSessionID: rest[0], GuestPath: rest[1], LocalPath: local, Progress: a.progress("download")})
	if err != nil {
		return err
	}
	if a.fmt == FormatJSON {
		return writeJSON(a.env.Stdout, res)
	}
	for _, w := range res.Warnings {
		a.warnf("%s", w)
	}
	_, err = fmt.Fprintf(a.env.Stdout, "Downloaded %d files (%d bytes) to %s.\n", res.Files, res.Bytes, term.SafeText(res.LocalPath))
	return err
}
