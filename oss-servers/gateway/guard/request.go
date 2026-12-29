// SPDX-License-Identifier: Apache-2.0

package guard

import "context"

// PreparedRequest holds the rules and scratch space for one inspection.
// Inspect it once, after taking an inspection slot.
type PreparedRequest struct{ inspector *inspector }

func (p *PreparedRequest) Inspect(ctx context.Context, body []byte, audioOutput bool) ([]byte, []Event, error) {
	return p.inspector.payload(ctx, body, requestPayload, audioOutput)
}

var requestCompiler = make(chan struct{}, 1)

// PrepareRequest compiles the exact policies for a request. At most one request
// compiles rules per process. Go's regexp compiler cannot interrupt a step, so
// a cancelled caller leaves immediately and the worker stops after that step.
// The worker owns only a copy of the policies and holds no inspection slot.
func PrepareRequest(ctx context.Context, policies ...Policy) (*PreparedRequest, error) {
	return prepareRequest(ctx, policies, requestCompiler, compilePolicies)
}

func prepareRequest(ctx context.Context, policies []Policy, slot chan struct{}, compile func(context.Context, []Policy, bool) (*inspector, error)) (*PreparedRequest, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	needsCompiler := false
	for _, p := range policies {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		needsCompiler = needsCompiler || len(p.Rules) > 0
	}
	if !needsCompiler {
		snapshot, err := copyPolicies(ctx, policies)
		if err != nil {
			return nil, err
		}
		g, err := compile(ctx, snapshot, true)
		if err != nil {
			return nil, err
		}
		return &PreparedRequest{g}, nil
	}
	select {
	case slot <- struct{}{}:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	snapshot, err := copyPolicies(ctx, policies)
	if err != nil {
		<-slot
		return nil, err
	}
	type result struct {
		inspector *inspector
		err       error
	}
	done := make(chan result, 1)
	go func() {
		defer func() { <-slot }()
		g, err := compile(ctx, snapshot, true)
		done <- result{g, err}
	}()
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case got := <-done:
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if got.err != nil {
			return nil, got.err
		}
		return &PreparedRequest{got.inspector}, nil
	}
}

func copyPolicies(ctx context.Context, policies []Policy) ([]Policy, error) {
	snapshot, err := copyPolicyList(ctx, policies)
	if err != nil {
		return nil, err
	}
	for i := range snapshot {
		p := &snapshot[i]
		p.Rules, err = copyPolicyList(ctx, p.Rules)
		if err != nil {
			return nil, err
		}
		for _, list := range []*[]string{&p.AllowNames, &p.DenyNames, &p.AllowTypes, &p.DenyTypes} {
			*list, err = copyPolicyList(ctx, *list)
			if err != nil {
				return nil, err
			}
		}
	}
	return snapshot, ctx.Err()
}

func copyPolicyList[T any](ctx context.Context, list []T) ([]T, error) {
	if list == nil {
		return nil, ctx.Err()
	}
	cloned := make([]T, len(list))
	for i := 0; i < len(list); i += 256 {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		end := min(len(list), i+256)
		copy(cloned[i:end], list[i:end])
	}
	return cloned, ctx.Err()
}
