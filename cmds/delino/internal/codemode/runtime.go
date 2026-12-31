// SPDX-License-Identifier: Apache-2.0

// Package codemode exposes a set of typed operations through search and execute.
package codemode

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/go-quickjs/go-quickjs"
)

const (
	maxCode   = 64 << 10
	maxResult = 1 << 20
	maxCalls  = 32
)

// Keep large offsets exact across operations, including a return trip to Go.
// Only JSON crosses the boundary. No client objects or credentials are bound.
const prelude = `
const decode = text => JSON.parse(text, (_, value, context) =>
    typeof value === "number" && Number.isInteger(value) && !Number.isSafeInteger(value)
        && /^-?[0-9]+$/.test(context.source) ? BigInt(context.source) : value);
const encode = value => JSON.stringify(value, (_, item) => {
    if (typeof item === "bigint") return JSON.rawJSON(String(item));
    if (typeof item === "number" && !Number.isFinite(item)) throw Error("Non-finite number");
    if (Number.isInteger(item) && !Number.isSafeInteger(item)) throw Error("Use BigInt for large integers");
    return item;
});
`

type operation func(context.Context, string, json.RawMessage) (json.RawMessage, error)

func evaluate(ctx context.Context, code string, catalog []byte, invoke operation) (json.RawMessage, error) {
	if len(code) > maxCode || strings.TrimSpace(code) == "" {
		return nil, errors.New("code must be a JavaScript function of 1 to 65536 bytes")
	}
	// The context also interrupts pending promises and JavaScript loops. Leave
	// room for a full 50-second SandRun wait and its final status response.
	limit := 55 * time.Second
	if invoke == nil {
		limit = 3 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	rt := quickjs.New(quickjs.WithMemoryLimit(32<<20), quickjs.WithoutCodeGeneration())
	defer rt.Close()
	var bindings string
	if invoke == nil {
		literal, err := json.Marshal(string(catalog))
		if err != nil {
			return nil, err
		}
		bindings = "const tools = JSON.parse(" + string(literal) + ");"
	} else {
		calls := 0
		err := rt.Set("dispatch", func(op, input quickjs.Value) (string, error) {
			if err := ctx.Err(); err != nil {
				return "", err
			}
			calls++
			if calls > maxCalls {
				return "", errors.New("operation limit exceeded")
			}
			if !op.IsString() || !input.IsString() {
				return "", errors.New("expected an operation name and JSON arguments")
			}
			name, raw := op.String(), json.RawMessage(input.String())
			if len(name) > 128 || len(raw) == 0 || len(raw) > maxResult || raw[0] != '{' || !json.Valid(raw) {
				return "", errors.New("invalid operation name or arguments")
			}
			data, err := invoke(ctx, name, raw)
			if err != nil {
				return "", err
			}
			if len(data) > maxResult {
				return "", errors.New("operation result exceeds 1 MiB")
			}
			return string(data), nil
		})
		if err != nil {
			return nil, err
		}
		bindings = "const call = (name, args = {}) => decode(dispatch(name, encode(args)));"
	}
	script := prelude + bindings + "\n(async () => encode((await (\n" + code + "\n)()) ?? null))()"
	v, err := rt.EvalContext(ctx, script)
	if err == nil {
		v, err = v.Await(ctx)
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil {
		line, _, _ := strings.Cut(err.Error(), "\n")
		return nil, errors.New(strings.TrimPrefix(strings.TrimPrefix(line, "quickjs: "), "Error: "))
	}
	if !v.IsString() {
		return nil, errors.New("return a JSON value")
	}
	raw := json.RawMessage(v.String())
	if len(raw) > maxResult || !json.Valid(raw) {
		return nil, fmt.Errorf("return a JSON value of at most %d bytes", maxResult)
	}
	return raw, nil
}
