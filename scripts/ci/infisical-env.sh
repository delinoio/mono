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
# Shell tracing would log credentials when builtins write the request files.
set +x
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
if [[ ! "$api_url" =~ ^https://[A-Za-z0-9.-]+(:[0-9]+)?$ ]]; then
  fail "INFISICAL_API_URL is not an HTTPS URL of an origin without a path."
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

umask 077
scratch="$(mktemp -d "${RUNNER_TEMP:-${TMPDIR:-/tmp}}/infisical-env.XXXXXX")"
trap 'rm -rf -- "$scratch"' EXIT
chmod 700 "$scratch"

# Sends one request with the curl configuration `$1` (the headers and the
# body stay out of the process arguments) and writes the response body to
# `$2`. Prints the HTTP status code; a transport failure prints nothing.
request() {
  local config="$1" body="$2" status
  status="$(curl --disable --silent --proto '=https' --max-time 30 \
    --retry 2 --config "$config" --output "$body" --write-out '%{http_code}' 2>/dev/null)" ||
    return $?
  printf '%s' "$status"
}

# 1. GitHub OIDC token. The default audience is the URL of the repository
#    owner, which is also the default audience of an Infisical OIDC identity.
printf 'url = "%s"\nheader = "Authorization: bearer %s"\n' \
  "$token_url" "$token_request_token" > "$scratch/oidc.conf"
if ! status="$(request "$scratch/oidc.conf" "$scratch/oidc.json")" || [[ "$status" != 200 ]]; then
  fail "GitHub did not issue an OIDC token (HTTP status ${status:-none})."
fi

# 2. Infisical access token. jq reads the JWT from the private OIDC response
#    and validates it before writing the login body.
jq -e -s --arg identityId "$identity_id" '
  select(length == 1) | .[0] | objects | .value | strings |
  select(length > 0 and (test("[^A-Za-z0-9_.-]") | not)) |
  {identityId: $identityId, jwt: .}
' "$scratch/oidc.json" > "$scratch/login-body.json" 2>/dev/null ||
  fail "GitHub returned no OIDC token."
# The scratch directory comes from RUNNER_TEMP or TMPDIR, so its path can hold a
# double quote, a backslash or a space. Inside the double quotes of a curl
# configuration file, a backslash starts an escape sequence and a double quote
# ends the value. The path is therefore escaped, so curl reads the same file
# for every scratch path. The other configuration values are checked above
# and cannot contain these characters.
backslash='\' quote='"'
body_file="$scratch/login-body.json"
body_file="${body_file//"$backslash"/"$backslash$backslash"}"
body_file="${body_file//"$quote"/"$backslash$quote"}"
printf '%s\n' \
  "url = \"$api_url/api/v1/auth/oidc-auth/login\"" \
  'header = "Content-Type: application/json"' \
  "data-binary = \"@$body_file\"" > "$scratch/login.conf"
if ! status="$(request "$scratch/login.conf" "$scratch/login.json")" || [[ "$status" != 200 ]]; then
  # Service error responses can include credentials from the request.
  fail "Infisical rejected the OIDC login of identity $identity_id (HTTP status ${status:-none})."
fi
# The login response must be exactly one JSON object with a string accessToken.
# A truncated or multi-document body makes jq fail, so no partial token is used.
# jq also rejects a token that contains a double quote, a backslash, a control
# character or white space (the characters of $unsafe) before the capture below:
# command substitution strips trailing line breaks, so a check after the
# capture would accept a token that ends with one and would send a different
# token than the one Infisical returned.
access_token="$(jq -r -e -s '
  select(length == 1) | .[0] | objects | .accessToken | strings |
  select(length > 0 and (test("[\"\\\\[:cntrl:][:space:]]") | not))
' "$scratch/login.json" 2>/dev/null)" || access_token=""
if [[ -z "$access_token" || "$access_token" =~ $unsafe ]]; then
  fail "Infisical returned no access token."
fi

# 3. Secrets of the folder.
query="projectId=$project_id&environment=$environment"
query+="&secretPath=$(jq -rn --arg path "$secret_path" '$path | @uri')"
query+="&recursive=false&includeImports=false&expandSecretReferences=true&viewSecretValue=true"
printf 'url = "%s"\nheader = "Authorization: Bearer %s"\n' \
  "$api_url/api/v4/secrets?$query" "$access_token" > "$scratch/secrets.conf"
if ! status="$(request "$scratch/secrets.conf" "$scratch/secrets.json")" || [[ "$status" != 200 ]]; then
  fail "Infisical did not list the secrets of $environment:$secret_path (HTTP status ${status:-none})."
fi

# Each problem is one line that names the secret, never its value.
required=()
case "$secret_path" in
  /servers/ownsand-api) required=(ACCOUNTS_API_ORIGIN LOGTO_TOKEN_ENDPOINT ACCOUNTS_M2M_CLIENT_ID ACCOUNTS_M2M_CLIENT_SECRET SANDRUN_CLIENT_ID) ;;
  /servers/sandrun-api) required=(ACCOUNTS_API_URL LOGTO_TOKEN_ENDPOINT LOGTO_M2M_CLIENT_ID LOGTO_M2M_CLIENT_SECRET SANDCREW_CLIENT_ID) ;;
  /servers/sandcrew-api) required=(ACCOUNTS_API_URL LOGTO_TOKEN_ENDPOINT SANDRUN_M2M_CLIENT_ID SANDRUN_M2M_CLIENT_SECRET) ;;
  /servers/sandflow-api) required=(ACCOUNTS_API_URL LOGTO_TOKEN_ENDPOINT LOGTO_M2M_CLIENT_ID LOGTO_M2M_CLIENT_SECRET) ;;
  /servers/gateway-api) required=(ACCOUNTS_API_URL LOGTO_M2M_CLIENT_ID LOGTO_M2M_CLIENT_SECRET) ;;
esac
problems="$(jq -rs --arg required "${required[*]}" '
  def valid_name: test("\\A[A-Za-z_][A-Za-z0-9_]*\\z");
  .[0] as $response |
  if length != 1 then "the response must contain exactly one JSON document"
  elif ($response | type != "object" or (.secrets | type) != "array") then "the response has no list of secrets"
  elif ($response.secrets | length) == 0 then "the folder has no secrets"
  else $response.secrets |
    (.[] | select((.secretKey | type) != "string") | "a secret has no name"),
    (.[] | select(.secretKey | type == "string") | .secretKey as $k |
      if ($k | valid_name | not) then "\($k | @json) is not a valid variable name"
      elif $k == "ADDR" then "ADDR is set by the deployment and must not be a secret"
      elif .secretValueHidden == true then "the value of \($k) is hidden from the identity"
      elif (.secretValue | type) != "string" then "\($k) has no value"
      elif (.secretValue | test("[\n\r\u0000]")) then "the value of \($k) contains a line break or NUL"
      else empty end),
    (($required | split(" ")[]) as $key |
      select(any(.[]; .secretKey == $key and (.secretValue | strings | test("\\S"))) | not) |
      "\($key) is required"),
    ([.[] | .secretKey | strings | select(valid_name)] |
      group_by(.)[] | select(length > 1) | "\(.[0]) is listed more than once")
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
