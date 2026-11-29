#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
#
# Prints the production configuration of one server as a Docker env file.
# `deploy-targets.sh servers` runs it once for each server and sends the
# output to `vps-deploy.sh`, which stores it as the env snapshot of the
# deployment.
#
# The helper signs in to Infisical as a machine identity with OIDC Auth. The
# credential is the GitHub Actions OIDC token of the job (the job needs
# `id-token: write`), so no long-lived Infisical credential exists. It then
# reads every secret of one folder of the Infisical environment, without
# secret imports and without subfolders, and prints one `NAME=value` line
# for each secret, sorted by name. The same secrets therefore give the same
# bytes, and the VPS reuses the snapshot of an earlier deployment.
#
# Docker reads an env file line by line and keeps the rest of the line after
# the first `=` as the value, without quote processing. The helper therefore
# fails, before it prints anything, when a name is not a valid variable name,
# when a value contains a line feed, a carriage return or NUL, when a secret
# is named `ADDR` (the deployment sets it), when the folder has no secret or
# when Infisical hides the values from the identity. Error messages name the
# secret but never print a value or a token.
#
# Usage:
#   infisical-env.sh <secret-path>     # for example /servers/accounts-api
#
# Environment:
#   INFISICAL_API_URL      HTTPS origin of the Infisical instance, for example
#                          https://us.infisical.com.
#   INFISICAL_IDENTITY_ID  ID of the machine identity with OIDC Auth.
#   INFISICAL_PROJECT_ID   ID of the Infisical project.
#   INFISICAL_ENVIRONMENT  environment slug (default prod).
#   ACTIONS_ID_TOKEN_REQUEST_URL, ACTIONS_ID_TOKEN_REQUEST_TOKEN
#                          set by GitHub Actions for a job with
#                          `id-token: write`.
#   RUNNER_TEMP            directory for the private scratch directory
#                          (default: the system temporary directory).
set -euo pipefail

if (( BASH_VERSINFO[0] < 4 || (BASH_VERSINFO[0] == 4 && BASH_VERSINFO[1] < 4) )); then
  echo "::error::$0 needs Bash 4.4 or newer, not $BASH_VERSION." >&2
  exit 2
fi

fail() {
  echo "::error::$1" >&2
  exit 1
}

if (( $# != 1 )); then
  echo "usage: $0 <secret-path>" >&2
  exit 2
fi
secret_path="$1"
api_url="${INFISICAL_API_URL:-}"
api_url="${api_url%/}"
identity_id="${INFISICAL_IDENTITY_ID:-}"
project_id="${INFISICAL_PROJECT_ID:-}"
environment="${INFISICAL_ENVIRONMENT:-prod}"
token_url="${ACTIONS_ID_TOKEN_REQUEST_URL:-}"
token_request_token="${ACTIONS_ID_TOKEN_REQUEST_TOKEN:-}"

# Every value below is written into a curl configuration file between double
# quotes, so it must not contain a quote, a backslash, a control character or
# white space. In a bracket expression of an extended regular expression, a
# backslash stands for itself.
unsafe='["\[:cntrl:][:space:]]'
if [[ ! "$secret_path" =~ ^(/[a-z0-9][a-z0-9._-]*)+$ ]]; then
  fail "the Infisical secret path ${secret_path@Q} is not an absolute folder path."
fi
if [[ ! "$api_url" =~ ^https://[A-Za-z0-9.-]+(:[0-9]+)?(/[A-Za-z0-9._~/-]*)?$ ]]; then
  fail "INFISICAL_API_URL is not an HTTPS URL."
fi
if [[ ! "$identity_id" =~ ^[A-Za-z0-9-]+$ ]]; then
  fail "INFISICAL_IDENTITY_ID is not set or is not an identity ID."
fi
if [[ ! "$project_id" =~ ^[A-Za-z0-9-]+$ ]]; then
  fail "INFISICAL_PROJECT_ID is not set or is not a project ID."
fi
if [[ ! "$environment" =~ ^[a-z0-9][a-z0-9-]*$ ]]; then
  fail "INFISICAL_ENVIRONMENT ${environment@Q} is not an environment slug."
fi
if [[ ! "$token_url" =~ ^https:// || "$token_url" =~ $unsafe ||
  -z "$token_request_token" || "$token_request_token" =~ $unsafe ]]; then
  fail "the job cannot request a GitHub OIDC token. Give the job the id-token: write permission."
fi

scratch="$(mktemp -d "${RUNNER_TEMP:-${TMPDIR:-/tmp}}/infisical-env.XXXXXX")"
trap 'rm -rf -- "$scratch"' EXIT
chmod 700 "$scratch"

# Sends one request with the curl configuration `$1` (the headers and the
# body stay out of the process arguments) and writes the response body to
# `$2`. Prints the HTTP status code; a transport failure prints nothing.
request() {
  local config="$1" body="$2"
  curl --disable --silent --show-error --proto '=https' --max-time 30 \
    --retry 2 --config "$config" --output "$body" --write-out '%{http_code}' || true
}

# Error messages of Infisical name the problem, not a secret value.
api_error() {
  jq -r '(.message // .error // empty) | strings' "$1" 2>/dev/null | head -c 300 || true
}

# 1. GitHub OIDC token. The default audience is the URL of the repository
#    owner, which is also the default audience of an Infisical OIDC identity.
( umask 077; printf 'url = "%s"\nheader = "Authorization: bearer %s"\n' \
  "$token_url" "$token_request_token" > "$scratch/oidc.conf" )
status="$(request "$scratch/oidc.conf" "$scratch/oidc.json")"
if [[ "$status" != 200 ]]; then
  fail "GitHub did not issue an OIDC token (HTTP status ${status:-none})."
fi
jwt="$(jq -r '.value | strings' "$scratch/oidc.json" 2>/dev/null || true)"
if [[ ! "$jwt" =~ ^[A-Za-z0-9_.-]+$ ]]; then
  fail "GitHub returned no OIDC token."
fi

# 2. Infisical access token.
( umask 077
  jq -n --arg identityId "$identity_id" --arg jwt "$jwt" \
    '{identityId: $identityId, jwt: $jwt}' > "$scratch/login-body.json"
  printf '%s\n' \
    "url = \"$api_url/api/v1/auth/oidc-auth/login\"" \
    'header = "Content-Type: application/json"' \
    "data-binary = \"@$scratch/login-body.json\"" > "$scratch/login.conf" )
status="$(request "$scratch/login.conf" "$scratch/login.json")"
if [[ "$status" != 200 ]]; then
  fail "Infisical rejected the OIDC login of identity $identity_id (HTTP status ${status:-none}): $(api_error "$scratch/login.json")"
fi
access_token="$(jq -r '.accessToken | strings' "$scratch/login.json" 2>/dev/null || true)"
if [[ -z "$access_token" || "$access_token" =~ $unsafe ]]; then
  fail "Infisical returned no access token."
fi

# 3. Secrets of the folder.
query="projectId=$project_id&environment=$environment"
query+="&secretPath=$(jq -rn --arg path "$secret_path" '$path | @uri')"
query+="&recursive=false&includeImports=false&expandSecretReferences=true&viewSecretValue=true"
( umask 077; printf 'url = "%s"\nheader = "Authorization: Bearer %s"\n' \
  "$api_url/api/v4/secrets?$query" "$access_token" > "$scratch/secrets.conf" )
status="$(request "$scratch/secrets.conf" "$scratch/secrets.json")"
if [[ "$status" != 200 ]]; then
  fail "Infisical did not list the secrets of $environment:$secret_path (HTTP status ${status:-none}): $(api_error "$scratch/secrets.json")"
fi

# Each problem is one line that names the secret, never its value.
problems="$(jq -r '
  if (.secrets | type) != "array" then "the response has no list of secrets"
  elif (.secrets | length) == 0 then "the folder has no secrets"
  else
    (.secrets[] | select((.secretKey | type) != "string") | "a secret has no name"),
    (.secrets[] | select(.secretKey | type == "string") | .secretKey as $k |
      if ($k | test("^[A-Za-z_][A-Za-z0-9_]*$") | not) then "\($k | @json) is not a valid variable name"
      elif $k == "ADDR" then "ADDR is set by the deployment and must not be a secret"
      elif .secretValueHidden == true then "the value of \($k) is hidden from the identity"
      elif (.secretValue | type) != "string" then "\($k) has no value"
      elif (.secretValue | test("[\n\r\u0000]")) then "the value of \($k) contains a line break or NUL"
      else empty end),
    ([.secrets[] | .secretKey | strings] | group_by(.)[] | select(length > 1) | "\(.[0]) is listed more than once")
  end' "$scratch/secrets.json" 2>/dev/null)" ||
  fail "Infisical returned a response for $environment:$secret_path that is not JSON."
if [[ -n "$problems" ]]; then
  while IFS= read -r problem; do
    echo "::error::$environment:$secret_path: $problem." >&2
  done <<< "$problems"
  exit 1
fi

jq -j '.secrets | sort_by(.secretKey)[] | "\(.secretKey)=\(.secretValue)\n"' "$scratch/secrets.json"
count="$(jq '.secrets | length' "$scratch/secrets.json")"
echo "Read $count variables from Infisical $environment:$secret_path." >&2
