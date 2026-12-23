// SPDX-License-Identifier: Apache-2.0
//
// The fake `go` of the `scripts/protos.sh` generation tests. It lives in its own
// module so that protos-fake-go.test.mjs can run it directly.

// Shell function of the fake tools. It creates `<gate>.reached`, then waits for
// `<gate>.release`. The limit ends an abandoned run after a failed test.
export const pauseFunction = `pause() {
  : > "$1.reached"
  for ((i = 0; i < 600; i++)); do
    if [[ -e "$1.release" ]]; then
      return 0
    fi
    sleep 0.05
  done
  exit 1
}`;

// Fake `go`. It accepts only `go run` with the pinned buf module and version that
// docs/protos-ownsand-api-contract.md records. The values are literals on purpose:
// a different invocation in scripts/protos.sh must fail the tests.
// `go run <module>@<version> <buf args>` then behaves like buf:
// `lint` and `format` succeed (`format` pauses at the gate FAKE_GO_PAUSE_FORMAT),
// and `generate --output <dir>` writes bindings per
// language. TypeScript runs must use the template and plugin of the binding
// package that --path names. The FAKE_GO_FAIL variable
// selects a failing generator: `go`, `ts` (every TypeScript target) or
// `ts-accounts` (only the delino/accounts target, which runs second).
export const fakeGo = `#!/usr/bin/env bash
set -euo pipefail
if [[ "\${1:-}" != "run" || "\${2:-}" != "github.com/bufbuild/buf/cmd/buf@v1.72.0" ]]; then
  echo "fake go: unexpected go invocation: go \${1:-} \${2:-}" >&2
  exit 2
fi
shift 2
subcommand="$1"
shift
${pauseFunction}
if [[ "$subcommand" == "format" && -n "\${FAKE_GO_PAUSE_FORMAT:-}" ]]; then
  pause "$FAKE_GO_PAUSE_FORMAT"
fi
if [[ "$subcommand" == "format" || "$subcommand" == "lint" ]]; then
  exit 0
fi
if [[ "$subcommand" != "generate" ]]; then
  echo "fake go: unexpected buf subcommand $subcommand" >&2
  exit 2
fi
out=""
ts=0
template=""
schemas="go"
while [[ $# -gt 0 ]]; do
  case "$1" in
    --output) out="$2"; shift 2 ;;
    --template) ts=1; template="$2"; shift 2 ;;
    --path) ts=1; schemas="$2"; shift 2 ;;
    *) shift ;;
  esac
done
if [[ "$ts" -eq 1 ]]; then
  package="$(cd "$PWD/$schemas" && pwd -P)"
  if [[ "$template" != "$package/buf.gen.yaml" ]]; then
    echo "fake go: TypeScript template mismatch for $schemas: expected $package/buf.gen.yaml, got \${template:-<missing>}" >&2
    exit 2
  fi
  plugin="$(command -v protoc-gen-es || true)"
  if [[ "$plugin" != "$package/node_modules/.bin/protoc-gen-es" ]]; then
    echo "fake go: protoc-gen-es path mismatch for $schemas: expected $package/node_modules/.bin/protoc-gen-es, got \${plugin:-<not found>}" >&2
    exit 2
  fi
fi
if [[ "\${FAKE_GO_EMPTY_TARGET:-}" == "$schemas" ]]; then
  exit 0
fi
if [[ "$ts" -eq 1 ]]; then
  if [[ "\${FAKE_GO_FAIL:-}" == "ts" ]] ||
    [[ "\${FAKE_GO_FAIL:-}" == "ts-accounts" && "$schemas" == "delino/accounts" ]]; then
    echo "fake go: TypeScript generator failure for $schemas" >&2
    exit 1
  fi
  mkdir -p "$out/$schemas/v1"
  echo "new ts $schemas" > "$out/$schemas/v1/new_pb.ts"
else
  if [[ "\${FAKE_GO_FAIL:-}" == "go" ]]; then
    echo "fake go: Go generator failure" >&2
    exit 1
  fi
  mkdir -p "$out/delino/ownsand/v1/v1connect"
  echo "new go" > "$out/delino/ownsand/v1/new.pb.go"
  echo "new go connect" > "$out/delino/ownsand/v1/v1connect/new.connect.go"
fi
`;
