// SPDX-License-Identifier: Apache-2.0

package ownsandcmd

import (
	"context"
	"flag"
	"fmt"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"google.golang.org/protobuf/types/known/durationpb"

	"github.com/delinoio/mono/go/ownsand"
	"github.com/delinoio/mono/go/ownsand/validate"
	pb "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

func (a *app) poolCreate(ctx context.Context, name string, args []string) error {
	fs := a.newFlags(name)
	poolName := nonEmptyStringVar(fs, "name", "unique pool name (required)")
	target := int32Var(fs, "target-count", -1, "desired idle sandboxes, 0 to 50 (required)")
	var spec ownsand.CreateSandboxParams
	if err := a.parseSandboxSpec(fs, args, &spec); err != nil {
		return err
	}
	if strings.TrimSpace(*poolName) == "" || len(*poolName) > 100 || !utf8.ValidString(*poolName) || strings.IndexFunc(*poolName, unicode.IsControl) >= 0 {
		return usageErr("--name must be a display name of at most 100 bytes")
	}
	if *target < 0 || *target > 50 {
		return usageErr("--target-count is required and must be 0 to 50")
	}
	req, err := spec.WarmPoolRequest(*poolName, *target)
	if err != nil {
		return usageErr("%v", err)
	}
	if req.OrganizationId, err = a.orgSetup(); err != nil {
		return err
	}
	res, err := a.client.WarmPools().Create(ctx, req)
	if err != nil {
		return err
	}
	return a.printMessage(res.GetWarmPool())
}

func (a *app) poolList(ctx context.Context, name string, args []string) error {
	fs := a.newFlags(name)
	page := addPageFlags(fs)
	if _, err := a.positional(fs, args); err != nil {
		return err
	}
	org, err := a.orgSetup()
	if err != nil {
		return err
	}
	res, err := a.client.WarmPools().List(ctx, &pb.ListWarmPoolsRequest{OrganizationId: org, PageSize: page.size, PageToken: page.token})
	if err != nil {
		return err
	}
	var rows [][]string
	for _, p := range res.GetWarmPools() {
		rows = append(rows, []string{p.WarmPoolId, p.Name, fmt.Sprint(p.TargetCount), fmt.Sprint(p.ReadyCount), fmt.Sprint(p.CreatingCount)})
	}
	return a.printList(res, res.GetNextPageToken(), []string{"ID", "NAME", "TARGET", "READY", "CREATING"}, rows)
}

func (a *app) poolID(fs *flag.FlagSet, args []string) (string, error) {
	rest, err := a.positional(fs, args, "warm-pool-id")
	if err != nil {
		return "", err
	}
	return rest[0], idArg("warm-pool-id", rest[0])
}

func (a *app) poolGet(ctx context.Context, name string, args []string) error {
	id, err := a.poolID(a.newFlags(name), args)
	if err != nil {
		return err
	}
	org, err := a.orgSetup()
	if err != nil {
		return err
	}
	res, err := a.client.WarmPools().Get(ctx, &pb.GetWarmPoolRequest{OrganizationId: org, WarmPoolId: id})
	if err != nil {
		return err
	}
	return a.printMessage(res.GetWarmPool())
}

func (a *app) poolUpdate(ctx context.Context, name string, args []string) error {
	fs := a.newFlags(name)
	target := int32Var(fs, "target-count", 0, "desired idle sandboxes, 0 to 50")
	idle := nonEmptyStringVar(fs, "idle-ttl", "idle TTL for new inventory")
	maxTTL := nonEmptyStringVar(fs, "max-ttl", "maximum TTL for new inventory")
	clearMax := fs.Bool("clear-max-ttl", false, "remove the maximum lifetime")
	clearLabels := fs.Bool("clear-labels", false, "remove all labels")
	labels := &multiFlag{name: "label"}
	fs.Var(labels, "label", "replace labels with key=value pairs (repeatable)")
	id, err := a.poolID(fs, args)
	if err != nil {
		return err
	}
	req := &pb.UpdateWarmPoolRequest{WarmPoolId: id, ClearMaxTtl: *clearMax}
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "target-count" {
			req.TargetCount = target
		}
	})
	if *target < 0 || *target > 50 {
		return usageErr("--target-count must be 0 to 50")
	}
	if *clearMax && *maxTTL != "" {
		return usageErr("--clear-max-ttl conflicts with --max-ttl")
	}
	if *clearLabels && labels.m != nil {
		return usageErr("--clear-labels conflicts with --label")
	}
	if *clearLabels || labels.m != nil {
		if err := validate.Labels(labels.m); err != nil {
			return usageErr("%v", err)
		}
		req.Labels = &pb.WarmPoolLabels{Labels: labels.m}
	}
	for _, ttl := range []struct {
		name, value string
		dest        **durationpb.Duration
	}{{"idle-ttl", *idle, &req.IdleTtl}, {"max-ttl", *maxTTL, &req.MaxTtl}} {
		if ttl.value == "" {
			continue
		}
		d, err := parseDuration(ttl.name, ttl.value)
		if err != nil {
			return err
		}
		if d <= 0 || d > 7*24*time.Hour {
			return usageErr("--%s must be positive and at most 7d", ttl.name)
		}
		*ttl.dest = durationpb.New(d)
	}
	if req.IdleTtl != nil && req.MaxTtl != nil && req.IdleTtl.AsDuration() > req.MaxTtl.AsDuration() {
		return usageErr("--idle-ttl cannot exceed --max-ttl")
	}
	if req.TargetCount == nil && req.Labels == nil && !*clearMax && req.IdleTtl == nil && req.MaxTtl == nil {
		return usageErr("provide at least one pool setting")
	}
	if req.OrganizationId, err = a.orgSetup(); err != nil {
		return err
	}
	res, err := a.client.WarmPools().Update(ctx, req)
	if err != nil {
		return err
	}
	return a.printMessage(res.GetWarmPool())
}

func (a *app) poolDelete(ctx context.Context, name string, args []string) error {
	id, err := a.poolID(a.newFlags(name), args)
	if err != nil {
		return err
	}
	org, err := a.orgSetup()
	if err != nil {
		return err
	}
	res, err := a.client.WarmPools().Delete(ctx, &pb.DeleteWarmPoolRequest{OrganizationId: org, WarmPoolId: id})
	if err != nil {
		return err
	}
	return a.printDone(res, "Deleted warm pool "+id+".")
}
