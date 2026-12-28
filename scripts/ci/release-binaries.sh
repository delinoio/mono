#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
#
# Binary release steps of `.github/workflows/deploy.yml` for the
# `github-release` deployables of the plan (`BINARIES`). Each subcommand is
# one workflow step, so that each secret reaches only the step that needs it:
#
#   build <cross|cgo> <out-dir>   build jobs, no secrets. `cross` builds every
#                                 platform without cgo and writes the license
#                                 notices; `cgo` builds the cgo platforms on a
#                                 native runner. Darwin executables go to
#                                 <out-dir>/darwin/<name>/, all other files to
#                                 <out-dir>/release/<name>/.
#   build-manifest-tool <file>    publish job, no secrets: compiles the release
#                                 manifest tool from the checkout into <file>.
#   sign-macos <in-dir> <out-dir> macOS signing job: Developer ID signature
#                                 with the hardened runtime and notarization.
#                                 Needs the APPLE_* secrets.
#   assemble <artifacts> <assets> publish job, no secrets: checks the
#                                 downloaded artifacts (<artifacts>/release and
#                                 <artifacts>/signed), adds the license files
#                                 of the checkout and writes SHA256SUMS.
#   publish <assets> <dir>        publish job, GH_TOKEN and RELEASES_R2_*: the
#                                 publication step. Checks each tag, the staged
#                                 files and the existing assets against the
#                                 signed manifest in <dir> (after
#                                 sign-manifests) before any write. Then, per
#                                 binary in plan order, creates or completes
#                                 its GitHub Release and uploads its signed
#                                 manifest before the next binary's release, so
#                                 a dependent binary is never public while the
#                                 manifest of its prerequisite is missing.
#   github-releases <assets> <dir>  GH_TOKEN: the release half of `publish`
#                                 alone, with the same checks.
#   fetch-manifests <dir>         publish job, RELEASES_R2_*: downloads the
#                                 current manifest and signature.
#   prepare-manifests <dir> <assets>  publish job, no secrets: adds the
#                                 releases with the built manifest tool.
#                                 When the current manifest lists a newer
#                                 version and the plan also has a binary
#                                 without an update manifest, it marks the
#                                 older one in <dir>/<name>/superseded, and the
#                                 later steps leave its manifest and GitHub
#                                 Release unchanged.
#   sign-manifests <dir>          publish job, the signing key only.
#   upload-manifests <dir>        RELEASES_R2_*: the manifest half of `publish`
#                                 alone: uploads each manifest and its
#                                 signature, then checks both public URLs.
#   has-manifests                 publish job, no secrets: writes
#                                 `has_manifests=true|false` to GITHUB_OUTPUT,
#                                 so that the workflow requires the signed
#                                 manifest artifact only for a release with an
#                                 update manifest.
#
# Environment:
#   BINARIES             plan `binaries` JSON (deploy-plan.mjs).
#   REPOSITORY           owner/repository, for the tags and download URLs.
#   SHA                  deployed revision; each tag must sit on a version
#                        commit whose parent is this revision.
#   RUNNER_TEMP          scratch directory.
#   GITHUB_STEP_SUMMARY  optional summary file.
#   RELEASE_MANIFEST_TOOL  release manifest tool that `build-manifest-tool`
#                        built in the same job, for `prepare-manifests` and
#                        `sign-manifests`. These steps never compile the tool
#                        themselves. It is never a file of another job: the
#                        tool runs next to the signing key.
#   APPLE_DEVELOPER_ID_CERTIFICATE_P12       base64 PKCS#12 Developer ID
#                                            Application certificate and key.
#   APPLE_DEVELOPER_ID_CERTIFICATE_PASSWORD  its password.
#   APPLE_NOTARY_API_KEY, APPLE_NOTARY_API_KEY_ID, APPLE_NOTARY_API_ISSUER_ID
#                        App Store Connect API key (`.p8` content) for
#                        notarytool.
#   NOTARY_TIMEOUT       notarytool wait limit (default 45m).
#   RELEASES_R2_ACCOUNT_ID, RELEASES_R2_ACCESS_KEY_ID,
#   RELEASES_R2_SECRET_ACCESS_KEY, RELEASES_R2_BUCKET
#                        R2 S3 API credentials of the releases bucket.
#   OWNSAND_AGENT_RELEASE_SIGNING_KEY  PKCS#8 PEM Ed25519 release key.
set -euo pipefail

# An empty CDPATH keeps `cd` from searching it and from printing the resolved
# directory, which would otherwise corrupt these command substitutions.
here="$(CDPATH= cd -- "$(dirname "$0")" && pwd)"
repo_root="$(CDPATH= cd -- "$here/../.." && pwd)"
summary="${GITHUB_STEP_SUMMARY:-/dev/null}"

usage() {
  echo "usage: $0 build <cross|cgo> <out> | build-manifest-tool <file> | sign-macos <in> <out> | assemble <artifacts> <assets> | github-releases <assets> <manifests> | publish <assets> <manifests> | fetch-manifests <dir> | prepare-manifests <dir> <assets> | sign-manifests <dir> | upload-manifests <dir> | has-manifests" >&2
  exit 2
}

# Requires one JSON document containing a nonempty list of release objects
# with the fields that these steps read.
require_binaries() {
  if ! jq -es 'length == 1 and (.[0] | type == "array" and length > 0 and all(.[];
      type == "object"
      and (.name | type == "string" and test("^[a-z0-9][a-z0-9._-]*$"))
      and (.dir | type == "string" and test("^cmds/[a-z0-9][a-z0-9-]*$"))
      and (.version | type == "string" and test("^(0|[1-9][0-9]*)\\.(0|[1-9][0-9]*)\\.(0|[1-9][0-9]*)$"))
      and (.binary | type == "string" and test("^[a-z0-9]([a-z0-9-]*[a-z0-9])?$"))
      and (.platforms | type == "array" and length > 0 and all(.[]; type == "string" and test("^(linux|darwin|windows)-(amd64|arm64)$")))
      and (.cgoPlatforms | type == "array" and all(.[]; . == "darwin-arm64"))
      and (.versionVariable | type == "string")
      and (.entitlements | type == "string")
      and (.licenseFiles | type == "array" and length > 0 and all(.[]; type == "string" and length > 0))
      and (.manifestObjectKey | type == "string")
      and (.manifestPublicUrl | type == "string")))' <<< "${BINARIES:-}" > /dev/null 2>&1; then
    echo "::error::BINARIES is not a nonempty list of binary releases: ${BINARIES:-<empty>}" >&2
    exit 1
  fi
}

require_env() {
  local name
  for name in "$@"; do
    if [[ -z "${!name:-}" ]]; then
      echo "::error::$name is not set. Store it as a secret of the releases environment." >&2
      exit 1
    fi
  done
}

# Prints the TSV rows name, version, dir, binary of every binary.
binary_rows() {
  jq -r '.[] | [.name, .version, .dir, .binary] | @tsv' <<< "$BINARIES"
}

# Prints the rows of `binary_rows` or `manifest_rows`, and only as a complete
# list: the producer succeeds and prints one row for each binary of the plan
# that matches the jq condition. The publication steps read the rows from this
# function before their loop, because the status of a process substitution does
# not reach a `set -e` caller, so a failed producer would end the loop early
# with success.
complete_rows() {
  local producer="$1" condition="$2" expected rows count=0
  if ! expected="$(jq "[.[] | select($condition)] | length" <<< "$BINARIES")" ||
    ! rows="$("$producer")"; then
    echo "::error::Could not list the planned binaries ($producer)." >&2
    return 1
  fi
  if [[ -n "$rows" ]]; then
    count="$(printf '%s\n' "$rows" | wc -l)"
    count="${count//[[:space:]]/}"
  fi
  if [[ "$count" != "$expected" ]]; then
    echo "::error::$producer listed $count of $expected planned binaries." >&2
    return 1
  fi
  printf '%s\n' "$rows"
}

# Prints the platforms of a binary that match a jq filter on (platform, cgo).
platforms_of() {
  local name="$1" filter="$2"
  jq -r --arg name "$name" ".[] | select(.name == \$name) | .cgoPlatforms as \$cgo | .platforms[] | . as \$p | (\$cgo | index(\$p) != null) as \$is_cgo | select($filter)" <<< "$BINARIES"
}

field_of() {
  jq -r --arg name "$1" --arg field "$2" '.[] | select(.name == $name) | .[$field] | if type == "array" then join(",") else . end' <<< "$BINARIES"
}

asset_name() {
  local binary="$1" platform="$2"
  if [[ "$platform" == windows-* ]]; then
    echo "$binary-$platform.exe"
  else
    echo "$binary-$platform"
  fi
}

sha256_line() {
  if command -v sha256sum > /dev/null; then
    sha256sum -- "$1"
  else
    shasum -a 256 -- "$1"
  fi
}

# Writes GO-LICENSE (the Go toolchain license; every binary statically links
# the Go standard library and runtime) and THIRD-PARTY-LICENSES.txt with the
# license files of every module that one of the platform builds links.
write_notices() (
  local name="$1" dir="$2" out="$3"
  local platform cgo module version module_dir file goroot work
  # shellcheck source=scripts/ci/nested-license-files.sh
  source "$here/nested-license-files.sh"
  # A retry must not leave an earlier notice available for assembly if it fails.
  rm -f -- "$out/THIRD-PARTY-LICENSES.txt"
  work="$(mktemp -d "$out/.notices.XXXXXXXX")"
  trap 'rm -rf -- "$work"' EXIT

  goroot="$(go env GOROOT < /dev/null)"
  if [[ ! -f "$goroot/LICENSE" ]]; then
    echo "::error::The Go toolchain at $goroot has no LICENSE file to ship as GO-LICENSE." >&2
    exit 1
  fi
  cp "$goroot/LICENSE" "$out/GO-LICENSE"
  # Scan each platform with the cgo setting that its build uses. Bind the
  # platform to `$p` first: inside `$cgo | index(...)` a bare `.` is `$cgo`.
  jq -r --arg name "$name" '.[] | select(.name == $name) | .cgoPlatforms as $cgo | .platforms[] | . as $p | [$p, (if ($cgo | index($p)) != null then "1" else "0" end)] | @tsv' \
    <<< "$BINARIES" > "$work/platforms"
  while IFS=$'\t' read -r -u 3 platform cgo; do
    GOOS="${platform%-*}" GOARCH="${platform#*-}" CGO_ENABLED="$cgo" \
      go list -deps -buildvcs=false -f '{{with .Module}}{{if not .Main}}{{.Path}}{{"\t"}}{{.Version}}{{"\t"}}{{.Dir}}{{"\t"}}{{$.Dir}}{{end}}{{end}}' "./$dir" < /dev/null
  done 3< "$work/platforms" > "$work/listed"
  # Bash `read` merges consecutive tabs, which are IFS whitespace, so a module
  # row with an empty version would shift the directory into the version
  # field. Separate the fields with the unit separator (0x1f) instead.
  cut -f 1-3 "$work/listed" | tr '\t' '\037' > "$work/modules"
  cut -f 1,4 "$work/listed" > "$work/packages"
  if ! sort -u "$work/modules" > "$work/sorted-modules"; then
    echo "::error::Could not sort the linked modules for $name." >&2
    exit 1
  fi

  {
    echo "Third-party licenses of $name"
    echo
    echo "This file holds the license files of every Go module that a release executable of $name links."
  } > "$work/THIRD-PARTY-LICENSES.txt"
  while IFS=$'\037' read -r -u 3 module version module_dir; do
    [[ -n "$module" ]] || continue
    # Keep the module directory out of the find patterns so its name is literal.
    if ! (
      [[ -n "$module_dir" ]] && cd -- "$module_dir" &&
        find . -maxdepth 2 -type f \( \( ! -path './*/*' \( -iname 'licen[cs]e*' -o -iname 'copying*' -o -iname 'notice*' -o -iname 'patents*' \) \) -o -ipath './licenses/*' \) -print0
    ) |
      sort -z > "$work/license-paths"; then
      echo "::error::Could not enumerate license files for module $module $version that $name links." >&2
      exit 1
    fi
    if [[ ! -s "$work/license-paths" ]]; then
      echo "::error::Module $module $version that $name links has no license file in $module_dir." >&2
      exit 1
    fi
    if ! nested_license_files "$module" "$module_dir" "$work/packages" > "$work/nested-license-paths"; then
      echo "::error::Could not enumerate nested license files for module $module $version that $name links." >&2
      exit 1
    fi
    cat "$work/nested-license-paths" >> "$work/license-paths"
    # A process substitution would hide the exit status of this sort.
    if ! sort -z "$work/license-paths" > "$work/sorted-license-paths"; then
      echo "::error::Could not sort the license files for module $module $version that $name links." >&2
      exit 1
    fi
    while IFS= read -r -d '' file; do
      {
        echo
        echo "================================================================"
        echo "$module $version: ${file#./}"
        echo "================================================================"
        echo
        cat -- "$module_dir/$file"
      } >> "$work/THIRD-PARTY-LICENSES.txt"
    done < "$work/sorted-license-paths"
  done 3< "$work/sorted-modules"
  mv -- "$work/THIRD-PARTY-LICENSES.txt" "$out/THIRD-PARTY-LICENSES.txt"
)

# The host executable must print the planned version with zero or one LF.
# Keep stdout in a file because Bash command substitution removes trailing LFs
# and cannot store NUL bytes.
check_host_version() (
  local executable="$1" version="$2" work status=0
  work="$(mktemp -d "${TMPDIR:-/tmp}/release-version.XXXXXXXX")"
  trap 'rm -rf -- "$work"' EXIT

  "$executable" version < /dev/null 2> "$work/stderr" > "$work/stdout" || status=$?
  if (( status != 0 )); then
    echo "::error::$executable version exited with status $status (standard error: $(tr '\n' ' ' < "$work/stderr")), expected status 0 with version $version." >&2
    exit 1
  fi

  printf '%s' "$version" > "$work/expected"
  if cmp -s "$work/stdout" "$work/expected"; then
    return 0
  fi
  printf '\n' >> "$work/expected"
  if ! cmp -s "$work/stdout" "$work/expected"; then
    echo "::error::$executable version must print exactly $version on standard output with at most one trailing LF." >&2
    exit 1
  fi
)

# Compiles the release manifest tool from this checkout. It signs the release
# manifests, so the publish job compiles the reviewed source itself and never
# runs a program that another job built. The tool imports only the standard
# library (repository-rules.mjs checks this), and `GOPROXY=off` makes a module
# download fail instead of adding third-party code.
build_manifest_tool() {
  mkdir -p "$(dirname -- "$1")"
  CGO_ENABLED=0 GOPROXY=off go build -trimpath -buildvcs=false -o "$1" \
    ./cmds/ownsand-agent/release-manifest < /dev/null
}

build() {
  local mode="$1" out="$2"
  require_binaries
  case "$mode" in
    cross | cgo) ;;
    *) usage ;;
  esac
  local name version dir binary platform asset target ldflags variable
  local host filter
  host="$(go env GOHOSTOS < /dev/null)-$(go env GOHOSTARCH < /dev/null)"
  # jq filters of platforms_of; `$is_cgo` is a jq variable.
  # shellcheck disable=SC2016
  filter='($is_cgo | not)'
  if [[ "$mode" == cgo ]]; then
    # shellcheck disable=SC2016
    filter='$is_cgo'
  fi
  # An update-manifest release must not fail after the tags exist because the
  # agent has no built-in key. The publish job builds its own copy of the tool.
  if [[ "$mode" == cross ]] && has_manifests > /dev/null; then
    build_manifest_tool "$out/tools/release-manifest"
    RELEASE_MANIFEST_TOOL="$out/tools/release-manifest" run_manifest_tool check-keys
  fi
  echo "## Binary builds ($mode)" >> "$summary"
  while IFS=$'\t' read -r -u 3 name version dir binary; do
    if [[ "$dir" == cmds/delino-gateway ]]; then
      if [[ "$mode" == cross ]]; then
        # Package the console and target-specific notices once. The image
        # publisher loads these exact smoke-tested images without building.
        target="$out/release/$name"
        mkdir -p "$target"
        go run ./oss-servers/gateway/packaging build "v$version" "$out/gateway" < /dev/null
        go run ./oss-servers/gateway/packaging images "$out/gateway" < /dev/null
        cp "$out/gateway/$binary-v$version-linux-"{amd64,arm64}.tar.gz "$target/"
        docker save "$binary:v$version-amd64" "$binary:v$version-arm64" | gzip > "$out/gateway-images.tar.gz"
        sed 's/^/- /' "$out/gateway/SHA256SUMS" >> "$summary"
      fi
      continue
    fi
    variable="$(field_of "$name" versionVariable)"
    ldflags="-s -w"
    if [[ -n "$variable" ]]; then
      ldflags+=" -X $variable=$version"
    fi
    while IFS= read -r -u 4 platform; do
      [[ -n "$platform" ]] || continue
      if [[ "$mode" == cgo && "$platform" != "$host" ]]; then
        echo "::error::$name builds $platform with cgo, which needs a $platform runner, not $host." >&2
        exit 1
      fi
      asset="$(asset_name "$binary" "$platform")"
      if [[ "$platform" == darwin-* ]]; then
        target="$out/darwin/$name"
      else
        target="$out/release/$name"
      fi
      mkdir -p "$target"
      echo "::group::Build $name@$version for $platform"
      GOOS="${platform%-*}" GOARCH="${platform#*-}" CGO_ENABLED="$([[ "$mode" == cgo ]] && echo 1 || echo 0)" \
        go build -trimpath -buildvcs=false -ldflags "$ldflags" -o "$target/$asset" "./$dir" < /dev/null
      # `-trimpath` keeps `-ldflags` out of the build information, so run
      # the executable of the host platform to check its version.
      if [[ -n "$variable" && "$platform" == "$host" ]]; then
        check_host_version "$target/$asset" "$version"
      fi
      echo "::endgroup::"
      echo "- $name@$version: \`$asset\` ($(sha256_line "$target/$asset" | cut -d ' ' -f 1))" >> "$summary"
    done 4< <(platforms_of "$name" "$filter")
    if [[ "$mode" == cross ]]; then
      mkdir -p "$out/release/$name"
      write_notices "$name" "$dir" "$out/release/$name"
    fi
  done 3< <(binary_rows)
}

# Runs the release manifest tool that `build_manifest_tool` built. It never
# falls back to `go run`, because the steps that call it run next to secrets.
run_manifest_tool() {
  local tool="${RELEASE_MANIFEST_TOOL:-}"
  if [[ -z "$tool" || -L "$tool" || ! -f "$tool" ]]; then
    echo "::error::RELEASE_MANIFEST_TOOL is not the release manifest tool that build-manifest-tool built: ${tool:-<empty>}" >&2
    exit 1
  fi
  "$tool" "$@" < /dev/null
}

keychain=""
signing_work=""
# The user keychain search list before sign_macos added its keychain.
# Bash 3.2 treats an empty array as unset under `set -u`. Expand the list
# only when it has entries, and keep each path as a separate argument.
keychain_search_list=()
keychain_search_list_saved=""
cleanup_signing() {
  # The exit status of the step that triggered the EXIT trap. Read it first.
  local status=$? restore_status=0
  if [[ -n "$keychain_search_list_saved" ]]; then
    # A failed restore leaves the runner with the wrong search list, so report
    # it. The message carries only the exit status: the tool output and the
    # keychain password stay out of the log. The cleanup below still runs.
    security list-keychains -d user -s ${keychain_search_list[@]+"${keychain_search_list[@]}"} > /dev/null 2>&1 || restore_status=$?
    if (( restore_status != 0 )); then
      echo "::error::Cannot restore the user keychain search list (security exit status $restore_status)." >&2
    fi
  fi
  if [[ -n "$keychain" ]]; then
    security delete-keychain "$keychain" > /dev/null 2>&1 || true
  fi
  if [[ -n "$signing_work" ]]; then
    rm -rf -- "$signing_work"
  fi
  # A restore failure fails an otherwise successful step. A step that already
  # failed keeps its own exit status, which `exit` in a trap would replace.
  if (( status == 0 && restore_status != 0 )); then
    exit 1
  fi
}

# Signs and notarizes every darwin executable. A bare executable cannot carry
# a stapled ticket, so notarization is verified with the notarytool status
# and an online `codesign --check-notarization` check, and Gatekeeper checks
# the ticket online on a user's Mac.
sign_macos() {
  local in="$1" out="$2"
  require_binaries
  require_env APPLE_DEVELOPER_ID_CERTIFICATE_P12 APPLE_DEVELOPER_ID_CERTIFICATE_PASSWORD \
    APPLE_NOTARY_API_KEY APPLE_NOTARY_API_KEY_ID APPLE_NOTARY_API_ISSUER_ID
  local work="$RUNNER_TEMP/macos-signing"
  rm -rf "$work"
  mkdir -p "$work"
  chmod 700 "$work"
  keychain="$work/release.keychain-db"
  signing_work="$work"
  local keychain_password
  keychain_password="$(openssl rand -hex 32)"
  # The keychain and the key files live only for this job; remove them also
  # on failure.
  trap cleanup_signing EXIT
  ( umask 077; base64 --decode > "$work/certificate.p12" <<< "$APPLE_DEVELOPER_ID_CERTIFICATE_P12" )
  ( umask 077; printf '%s\n' "$APPLE_NOTARY_API_KEY" > "$work/notary-key.p8" )
  security create-keychain -p "$keychain_password" "$keychain"
  security set-keychain-settings -lut 21600 "$keychain"
  security unlock-keychain -p "$keychain_password" "$keychain"
  security import "$work/certificate.p12" -k "$keychain" -P "$APPLE_DEVELOPER_ID_CERTIFICATE_PASSWORD" -T /usr/bin/codesign > /dev/null
  security set-key-partition-list -S apple-tool:,apple:,codesign: -s -k "$keychain_password" "$keychain" > /dev/null
  # `codesign --keychain` finds the identity only in a keychain of the
  # search list ("no identity found" otherwise), so put the job keychain
  # first and keep the existing entries. Each entry is a separate argument;
  # cleanup restores the saved list before it deletes the keychain.
  local keychain_list entry
  if ! keychain_list="$(security list-keychains -d user)"; then
    echo "::error::Cannot read the user keychain search list." >&2
    exit 1
  fi
  while IFS= read -r entry; do
    entry="${entry#"${entry%%[![:space:]]*}"}"
    entry="${entry#\"}"
    entry="${entry%\"}"
    [[ -n "$entry" ]] && keychain_search_list+=("$entry")
  done <<< "$keychain_list"
  keychain_search_list_saved=1
  security list-keychains -d user -s "$keychain" ${keychain_search_list[@]+"${keychain_search_list[@]}"}
  rm -f "$work/certificate.p12"
  local identities identity
  identities="$(security find-identity -v -p codesigning "$keychain" | grep -c '"Developer ID Application: ' || true)"
  if [[ "$identities" != 1 ]]; then
    echo "::error::APPLE_DEVELOPER_ID_CERTIFICATE_P12 must hold exactly one Developer ID Application identity, found $identities." >&2
    exit 1
  fi
  identity="$(security find-identity -v -p codesigning "$keychain" | sed -n 's/.*"\(Developer ID Application: .*\)"$/\1/p')"
  echo "## macOS signing" >> "$summary"
  echo "Identity: \`$identity\`" >> "$summary"
  local name version dir binary platform asset source target entitlements submission status id
  while IFS=$'\t' read -r -u 3 name version dir binary; do
    entitlements="$(field_of "$name" entitlements)"
    while IFS= read -r -u 4 platform; do
      [[ -n "$platform" ]] || continue
      asset="$(asset_name "$binary" "$platform")"
      source="$in/$name/$asset"
      if [[ ! -f "$source" || -L "$source" ]]; then
        echo "::error::The build artifact has no regular file $name/$asset." >&2
        exit 1
      fi
      mkdir -p "$out/$name"
      target="$out/$name/$asset"
      cp -- "$source" "$target"
      chmod 755 "$target"
      echo "::group::Sign and notarize $name@$version for $platform"
      local args=(--force --sign "$identity" --keychain "$keychain" --options runtime --timestamp --identifier "io.delino.$binary")
      if [[ -n "$entitlements" ]]; then
        args+=(--entitlements "$repo_root/$entitlements")
      fi
      codesign "${args[@]}" "$target" < /dev/null
      codesign --verify --strict --verbose=2 "$target" < /dev/null
      if [[ -n "$entitlements" ]] && ! codesign --display --entitlements - --xml "$target" < /dev/null 2> /dev/null \
        | plutil -convert json -o - -- - 2> /dev/null \
        | jq -e 'objects | .["com.apple.security.virtualization"] == true' > /dev/null; then
        echo "::error::Cannot confirm an enabled com.apple.security.virtualization entitlement for $asset after signing." >&2
        exit 1
      fi
      # notarytool accepts a zip, a disk image or a package, not a bare
      # executable.
      ditto -c -k --keepParent "$target" "$work/$asset.zip" < /dev/null
      submission="$(xcrun notarytool submit "$work/$asset.zip" --key "$work/notary-key.p8" \
        --key-id "$APPLE_NOTARY_API_KEY_ID" --issuer "$APPLE_NOTARY_API_ISSUER_ID" \
        --wait --timeout "${NOTARY_TIMEOUT:-45m}" --output-format json < /dev/null)" || true
      status="$(jq -r '.status // empty' <<< "$submission" 2> /dev/null || true)"
      id="$(jq -r '.id // empty' <<< "$submission" 2> /dev/null || true)"
      if [[ "$status" != Accepted ]]; then
        echo "::error::Notarization of $asset ended with status ${status:-unknown} (submission ${id:-none})." >&2
        if [[ -n "$id" ]]; then
          xcrun notarytool log "$id" --key "$work/notary-key.p8" --key-id "$APPLE_NOTARY_API_KEY_ID" \
            --issuer "$APPLE_NOTARY_API_ISSUER_ID" < /dev/null >&2 || true
        fi
        exit 1
      fi
      # `spctl --assess` has types only for apps (execute), disk images
      # (open) and installer packages (install), not for a bare
      # command-line executable. Apple's DTS guidance checks such code with
      # the `notarized` code requirement, which finds the ticket online.
      if ! codesign -vvvv -R=notarized --check-notarization "$target" < /dev/null > "$work/notarization-check.txt" 2>&1; then
        echo "::error::codesign does not accept $asset as notarized: $(tr '\n' ' ' < "$work/notarization-check.txt")" >&2
        exit 1
      fi
      rm -f "$work/$asset.zip"
      echo "::endgroup::"
      echo "- $name@$version: \`$asset\`, notarization \`$id\` Accepted" >> "$summary"
    done 4< <(platforms_of "$name" 'startswith("darwin-")')
  done 3< <(binary_rows)
}

# Fails unless the path is a regular file and not a symbolic link.
require_regular_file() {
  local source="$1"
  if [[ ! -f "$source" || -L "$source" ]]; then
    echo "::error::Missing or not a regular file: $source" >&2
    exit 1
  fi
}

# Copies one artifact file after checking that it is a regular file.
take() {
  local source="$1" target="$2"
  require_regular_file "$source"
  cp -- "$source" "$target"
}

# Validates every package of the plan before it writes any of them, so a bad
# input of a later package leaves the output of an earlier one unchanged.
assemble() {
  local artifacts="$1" assets="$2"
  require_binaries
  assemble_pass check "$artifacts" "$assets"
  assemble_pass write "$artifacts" "$assets"
}

# Checks each planned package. The write pass then copies its files and writes
# its SHA256SUMS; the check pass changes no output file.
assemble_pass() {
  local pass="$1" artifacts="$2" assets="$3"
  local name version dir binary platform asset file entry output inventory status
  local -a executables licenses inventory_dirs notices installers
  local -A expected_artifacts expected_output
  while IFS=$'\t' read -r -u 3 name version dir binary; do
    output="$assets/$name"
    executables=()
    expected_artifacts=()
    expected_output=([SHA256SUMS]=1)
    inventory_dirs=("release/$name")
    notices=(GO-LICENSE THIRD-PARTY-LICENSES.txt)
    # Each Gateway archive carries its own Go and console notices.
    if [[ "$dir" == cmds/delino-gateway ]]; then
      notices=()
    fi
    while IFS= read -r -u 4 platform; do
      if [[ "$dir" == cmds/delino-gateway ]]; then
        asset="$binary-v$version-$platform.tar.gz"
      else
        asset="$(asset_name "$binary" "$platform")"
      fi
      if [[ "$platform" == darwin-* ]]; then
        file="signed/$name/$asset"
        inventory_dirs+=("signed/$name")
      else
        file="release/$name/$asset"
      fi
      executables+=("$file")
      expected_artifacts["$file"]=1
      expected_output["$asset"]=1
    done 4< <(platforms_of "$name" 'true')
    if [[ "$name" == ownsand-agent && ( "${OWNSAND_INSTALLERS:-}" == true || "${OWNSAND_INSTALLERS:-}" == macos ) ]]; then
      inventory_dirs+=("macos-installers/$name")
      installers=("macos-installers/$name/$binary-darwin-arm64.pkg")
      if [[ "$OWNSAND_INSTALLERS" == true ]]; then
        inventory_dirs+=("windows-installers/$name")
        installers+=("windows-installers/$name/$binary-windows-amd64-setup.exe"
          "windows-installers/$name/$binary-windows-arm64-setup.exe")
      fi
      for file in "${installers[@]}"; do
        executables+=("$file")
        expected_artifacts["$file"]=1
        expected_output["${file##*/}"]=1
      done
    fi
    for file in "${notices[@]}"; do
      expected_artifacts["release/$name/$file"]=1
      expected_output["$file"]=1
    done
    mapfile -t licenses < <(jq -r --arg name "$name" '.[] | select(.name == $name) | .licenseFiles[]' <<< "$BINARIES")
    for file in "${licenses[@]}"; do
      expected_output["${file##*/}"]=1
    done

    if [[ -L "$output" || ( -e "$output" && ! -d "$output" ) ]]; then
      echo "::error::The output directory for $name is not a real directory: $output. Use a clean output directory." >&2
      exit 1
    fi
    if [[ -d "$output" ]]; then
      (cd -- "$output" && find . -mindepth 1 -maxdepth 1 -print0) |
        while IFS= read -r -d '' entry; do
          asset="${entry#./}"
          file="$output/$asset"
          if [[ -z "${expected_output[$asset]:-}" || ! -f "$file" || -L "$file" ]]; then
            echo "::error::The output for $name contains an unexpected or nonregular entry: $file. Use a clean output directory." >&2
            exit 1
          fi
        done
    fi

    # Every planned artifact directory and its parent must be a real,
    # readable directory: a symlink or an unreadable directory would hide or
    # redirect the files that become release assets. Check and inventory the
    # artifacts before any output receives a file.
    local -A seen_dirs=()
    for file in "${inventory_dirs[@]}"; do
      [[ -n "${seen_dirs[$file]:-}" ]] && continue
      seen_dirs["$file"]=1
      for entry in "${file%%/*}" "$file"; do
        if [[ ! -d "$artifacts/$entry" || -L "$artifacts/$entry" || ! -r "$artifacts/$entry" || ! -x "$artifacts/$entry" ]]; then
          echo "::error::The artifact directory for $name is not a real, readable directory: $artifacts/$entry" >&2
          exit 1
        fi
      done
    done
    # The build artifacts must hold exactly the planned files: no symlink,
    # special file, directory or extra file may become a release asset. A
    # failing `find` fails the assembly instead of passing as an empty list.
    inventory="$(mktemp)"
    status=0
    (cd -- "$artifacts" && find "${!seen_dirs[@]}" -mindepth 1 -print0) > "$inventory" || status=$?
    if (( status != 0 )); then
      rm -f -- "$inventory"
      echo "::error::Cannot list the artifacts of $name (find exited with $status)." >&2
      exit 1
    fi
    while IFS= read -r -d '' entry; do
      if [[ -z "${expected_artifacts[$entry]:-}" ]]; then
        rm -f -- "$inventory"
        echo "::error::The artifacts of $name contain an unexpected entry: $entry" >&2
        exit 1
      fi
    done < "$inventory"
    rm -f -- "$inventory"

    # The inventory rejects extra entries only. Check that every planned
    # input is a regular file before any output receives a file, so a
    # missing or linked executable, notice or license file leaves a fresh
    # output absent and an existing output unchanged.
    for file in "${executables[@]}"; do
      require_regular_file "$artifacts/$file"
    done
    for file in "${notices[@]}"; do
      require_regular_file "$artifacts/release/$name/$file"
    done
    for file in "${licenses[@]}"; do
      require_regular_file "$repo_root/$file"
    done

    [[ "$pass" == write ]] || continue

    mkdir -p -- "$output"
    for file in "${executables[@]}"; do
      asset="${file##*/}"
      take "$artifacts/$file" "$output/$asset"
      if [[ "$dir" != cmds/delino-gateway ]]; then
        chmod -- 755 "$output/$asset"
      fi
    done
    for file in "${notices[@]}"; do
      take "$artifacts/release/$name/$file" "$output/$file"
    done
    for file in "${licenses[@]}"; do
      take "$repo_root/$file" "$output/${file##*/}"
    done
    # Hash every top-level regular file, the same selection that
    # `github_releases` uploads, so a dot-prefixed license file is covered
    # (`*` does not match it). SHA256SUMS is the manifest itself: a copy from
    # an earlier run in the same directory must not list itself.
    (cd -- "$output" && find . -maxdepth 1 -type f ! -name SHA256SUMS -print0 | LC_ALL=C sort -z |
      while IFS= read -r -d '' file; do sha256_line "${file#./}"; done) > "$assets/SHA256SUMS.tmp"
    mv -- "$assets/SHA256SUMS.tmp" "$output/SHA256SUMS"
  done 3< <(binary_rows)
}

# Checks that the tag exists, is annotated and sits on a commit whose only
# parent is the deployed revision, which the release job created.
check_tag() {
  local tag="$1" ref object commit parent
  ref="$(gh api "repos/$REPOSITORY/git/ref/tags/$tag" --jq '[.object.type, .object.sha] | @tsv' < /dev/null)" || {
    echo "::error::Tag $tag does not exist. The release job must push it first." >&2
    exit 1
  }
  if [[ "${ref%%$'\t'*}" != tag ]]; then
    echo "::error::Tag $tag is not an annotated tag of the release job." >&2
    exit 1
  fi
  object="${ref#*$'\t'}"
  commit="$(gh api "repos/$REPOSITORY/git/tags/$object" --jq 'select(.object.type == "commit") | .object.sha' < /dev/null)"
  parent=""
  if [[ -n "$commit" ]]; then
    parent="$(gh api "repos/$REPOSITORY/commits/$commit" --jq '.parents | map(.sha) | join(" ")' < /dev/null)"
  fi
  if [[ -z "$commit" || "$parent" != "$SHA" ]]; then
    echo "::error::Tag $tag is not on the version commit of the deployed revision $SHA (commit ${commit:-none}, parent ${parent:-none})." >&2
    exit 1
  fi
}

# Prints the SHA-256 of a file.
sha256_of() {
  local line
  line="$(sha256_line "$1")"
  echo "${line%% *}"
}

# Prints "<asset name><TAB><sha256>" for every artifact that the signed
# manifest lists for a version, nothing for a version it does not list. The
# asset name is the last segment of the recorded download URL.
signed_assets() {
  local manifest="$1" version="$2"
  jq -r --arg version "$version" '.releases[] | select(.version == $version) | (.artifacts[], .installers[]?) | [(.url | split("/") | last), .sha256] | @tsv' "$manifest"
}

# Prints the staged assets of a release directory, one path per line in sorted
# order. Fails, with a diagnostic, when `find` or `sort` fails (even after
# partial output), so a caller never receives a partial list. Prints nothing
# for a directory without a regular file. The two commands run one after the
# other, because the status of a producer in a pipeline or a process
# substitution does not reach a `set -e` caller.
list_assets() {
  local dir="$1" unsorted sorted
  if ! unsorted="$(find "$dir" -maxdepth 1 -type f -print)"; then
    echo "::error::Could not list the assets in $dir." >&2
    return 1
  fi
  if [[ -z "$unsorted" ]]; then
    return 0
  fi
  if ! sorted="$(sort <<< "$unsorted")"; then
    echo "::error::Could not sort the assets in $dir." >&2
    return 1
  fi
  printf '%s\n' "$sorted"
}

# Checks, before any GitHub mutation, the release of every planned binary
# against the signed manifest that `fetch-manifests` downloaded and
# `prepare-manifests` verified with the agent's built-in keys. A version that
# the signed manifest already lists is immutable: an agent that follows the
# manifest checks the recorded URL against the signed SHA-256, so an asset
# there must keep its bytes. The staged files and every existing asset that the
# manifest references must match the signed digests, or the run fails with the
# tag and the asset name.
#
# Fills the arrays that `github_releases` reads: `listed` (name -> 1 when the
# signed manifest lists the version), `release_json` (name -> the existing
# release), `existing_assets` (name -> the asset names of the release) and
# `asset_files` (name -> the sorted staged asset paths, one per line). It lists
# the staged assets of every planned release here, so a listing failure of a
# later release stops the run before `github_releases` changes any release.
check_release_assets() {
  local assets="$1" manifests="$2"
  local name version dir binary tag key current asset digest staged remote work inventory rows
  local -A signed
  rows="$(complete_rows binary_rows true)" || exit 1
  work="$(mktemp -d)"
  # Quote the path now so the trap can run even after the local variable goes
  # out of scope. Keep the original exit status if cleanup fails.
  trap "rm -rf -- $(printf '%q' "$work") || :" EXIT
  while IFS=$'\t' read -r -u 3 name version dir binary; do
    tag="$name@$version"
    check_tag "$tag"
    asset_files[$name]="$(list_assets "$assets/$name")" || exit 1
    if [[ -z "${asset_files[$name]}" ]]; then
      echo "::error::No assets for $tag; run assemble first." >&2
      exit 1
    fi
    # No release of a superseded version is read or changed.
    is_superseded "$manifests" "$name" && continue
    if release_json[$name]="$(gh release view "$tag" --repo "$REPOSITORY" --json isDraft,assets < /dev/null 2>&1)"; then
      existing_assets[$name]="$(jq -r '.assets[].name' <<< "${release_json[$name]}")"
    elif [[ "${release_json[$name]}" == *"release not found"* ]]; then
      unset "release_json[$name]"
    else
      echo "::error::Could not read release $tag: ${release_json[$name]}" >&2
      exit 1
    fi
    key="$(field_of "$name" manifestObjectKey)"
    [[ -n "$key" ]] || continue
    if [[ ! -f "$manifests/$name/manifest.json" ]]; then
      echo "::error::$manifests/$name/manifest.json is missing; run fetch-manifests and prepare-manifests first." >&2
      exit 1
    fi
    current="$manifests/$name/current.json"
    [[ -f "$current" ]] || continue
    signed=()
    # Read the inventory before the loop, because the status of a process
    # substitution does not reach a `set -e` caller. A failed read, even after
    # partial output, must stop the run: otherwise a listed version looks like an
    # unlisted one and loses the digest checks below.
    if ! inventory="$(signed_assets "$current" "$version")"; then
      echo "::error::Could not read the signed asset inventory of $name ($tag) from $current." >&2
      exit 1
    fi
    while IFS=$'\t' read -r asset digest; do
      [[ -n "$asset" ]] && signed[$asset]="$digest"
    done <<< "$inventory"
    (( ${#signed[@]} > 0 )) || continue
    listed[$name]=1
    for asset in "${!signed[@]}"; do
      staged="$assets/$name/$asset"
      if [[ ! -f "$staged" ]]; then
        echo "::error::The signed manifest lists $asset for $tag, but this run staged no such asset." >&2
        exit 1
      fi
      if [[ "$(sha256_of "$staged")" != "${signed[$asset]}" ]]; then
        echo "::error::The staged $asset of $tag differs from the SHA-256 that the signed manifest records. A listed version is never rebuilt; release a new version." >&2
        exit 1
      fi
      if grep -Fxq -- "$asset" <<< "${existing_assets[$name]:-}"; then
        remote="$work/$name-$asset"
        gh release download "$tag" --repo "$REPOSITORY" --pattern "$asset" --output "$remote" < /dev/null
        if [[ "$(sha256_of "$remote")" != "${signed[$asset]}" ]]; then
          echo "::error::The existing $asset of $tag does not match the SHA-256 that the signed manifest records. Do not overwrite it; restore the recorded asset by hand." >&2
          exit 1
        fi
        rm -f "$remote"
      fi
    done
  done 3<<< "$rows"
  rm -rf -- "$work"
  trap - EXIT
}

# Publishes the GitHub Release of one planned binary. It reads the arrays that
# the caller declared and `check_release_assets` filled: `listed`,
# `release_json`, `existing_assets` and `asset_files`. For a version that the
# signed manifest lists, assets are only added (never overwritten) and the
# existing ones are reused; any other existing release is completed with the
# assets of this run, as before.
publish_release() {
  local name="$1" version="$2" dir="$3" manifests="$4"
  local tag="$name@$version" files file missing draft notes
  if is_superseded "$manifests" "$name"; then
    echo "::notice::Release $tag is superseded by a newer listed version; leaving it unchanged."
    echo "- \`$tag\`: not published, the signed manifest lists a newer version" >> "$summary"
    return 0
  fi
  # The list that `check_release_assets` collected and checked.
  mapfile -t files <<< "${asset_files[$name]}"
  if [[ -n "${release_json[$name]:-}" ]]; then
    draft="$(jq -r '.isDraft' <<< "${release_json[$name]}")"
    if [[ -n "${listed[$name]:-}" ]]; then
      # The signed manifest records the URLs of this version: keep every
      # existing asset and add only the missing ones without overwriting.
      missing=()
      for file in "${files[@]}"; do
        if ! grep -Fxq -- "$(basename "$file")" <<< "${existing_assets[$name]:-}"; then
          missing+=("$file")
        fi
      done
      echo "::notice::Release $tag is listed in the signed manifest; keeping its existing assets."
      if (( ${#missing[@]} > 0 )); then
        gh release upload "$tag" --repo "$REPOSITORY" "${missing[@]}" < /dev/null
      fi
    else
      # A rerun after a failed later step, for a version that no signed
      # manifest lists yet: replace the assets with the ones of this run.
      echo "::notice::Release $tag exists; uploading its assets again."
      gh release upload "$tag" --repo "$REPOSITORY" --clobber "${files[@]}" < /dev/null
    fi
    if [[ "$draft" == true ]]; then
      gh release edit "$tag" --repo "$REPOSITORY" --draft=false --latest=false < /dev/null
    fi
  else
    notes="Release of \`$name\` $version from $SHA. See [the changelog](https://github.com/$REPOSITORY/blob/$name%40$version/$dir/CHANGELOG.md). Verify the downloads with \`SHA256SUMS\`."
    # Not the repository's "latest" release: the tags of every package
    # share one release list.
    gh release create "$tag" --repo "$REPOSITORY" --verify-tag --title "$tag" \
      --notes "$notes" --latest=false "${files[@]}" < /dev/null
  fi
  echo "- [\`$tag\`](https://github.com/$REPOSITORY/releases/tag/$name%40$version): ${#files[@]} assets" >> "$summary"
}

# Publishes the GitHub Release of every planned binary. All checks run first:
# no asset changes before every tag, staged file and existing asset is
# checked. See `publish_release` for the writes. `publish_binaries` is the
# step of the workflow; this one publishes the releases alone.
github_releases() {
  local assets="$1" manifests="$2"
  require_binaries
  require_env REPOSITORY SHA GH_TOKEN
  echo "## GitHub Releases" >> "$summary"
  local -A listed=() release_json=() existing_assets=() asset_files=()
  check_release_assets "$assets" "$manifests"
  local name version dir binary rows
  rows="$(complete_rows binary_rows true)" || exit 1
  while IFS=$'\t' read -r -u 3 name version dir binary; do
    publish_release "$name" "$version" "$dir" "$manifests"
  done 3<<< "$rows"
}

# Prints the rows name, version, binary, object key and public URL of every
# binary with an update manifest.
manifest_rows() {
  jq -r '.[] | select(.manifestObjectKey != "") | [.name, .version, .binary, .manifestObjectKey, .manifestPublicUrl] | @tsv' <<< "$BINARIES"
}

# Returns success when a planned binary has an update manifest. The manifest
# steps do nothing, and need no secret, for a run without one.
has_manifests() {
  local status=0
  jq -e 'any(.[]; .manifestObjectKey != "")' <<< "$BINARIES" > /dev/null || status=$?
  case "$status" in
    0) return 0 ;;
    # `jq -e` exits with 1 for a `false` result and with another status when it
    # fails. A failure must not skip the manifest steps with success.
    1)
      echo "::notice::No planned binary release has an update manifest."
      return 1
      ;;
    *)
      echo "::error::Could not check the plan for update manifests (jq exit status $status)." >&2
      exit 1
      ;;
  esac
}

# Writes `has_manifests=true` or `has_manifests=false` to the step output. The
# plan is required, so a malformed plan fails instead of reading as "false".
report_has_manifests() {
  require_binaries
  if has_manifests; then
    echo "has_manifests=true" >> "${GITHUB_OUTPUT:-/dev/null}"
  else
    echo "has_manifests=false" >> "${GITHUB_OUTPUT:-/dev/null}"
  fi
}

r2_url() {
  echo "https://$RELEASES_R2_ACCOUNT_ID.r2.cloudflarestorage.com/$RELEASES_R2_BUCKET/$1"
}

# curl configuration with the R2 credentials, so that they are not in the
# process arguments.
r2_config() {
  printf 'user = "%s:%s"\n' "$RELEASES_R2_ACCESS_KEY_ID" "$RELEASES_R2_SECRET_ACCESS_KEY"
  printf 'aws-sigv4 = "aws:amz:auto:s3"\n'
}

# Downloads one object. Prints the HTTP status: 200, or 404 when the object
# does not exist; any other result fails.
r2_get() {
  local key="$1" out="$2" code
  code="$(curl --config <(r2_config) -sS --retry 3 -o "$out" -w '%{http_code}' "$(r2_url "$key")" < /dev/null)" || {
    echo "::error::Could not download $key from the releases bucket." >&2
    exit 1
  }
  case "$code" in
    200 | 404) echo "$code" ;;
    *)
      echo "::error::Downloading $key from the releases bucket returned HTTP $code." >&2
      exit 1
      ;;
  esac
}

r2_put() {
  local key="$1" file="$2" type="$3" code
  code="$(curl --config <(r2_config) -sS --retry 3 -o /dev/null -w '%{http_code}' \
    -X PUT -H "Content-Type: $type" -H "Cache-Control: no-cache" \
    --data-binary "@$file" "$(r2_url "$key")" < /dev/null)" || {
    echo "::error::Could not upload $key to the releases bucket (curl exit $?, HTTP ${code:-unknown})." >&2
    return 1
  }
  if [[ "$code" != 2[0-9][0-9] ]]; then
    echo "::error::Uploading $key to the releases bucket returned HTTP $code." >&2
    return 1
  fi
}

require_r2() {
  require_env RELEASES_R2_ACCOUNT_ID RELEASES_R2_ACCESS_KEY_ID RELEASES_R2_SECRET_ACCESS_KEY RELEASES_R2_BUCKET
  if [[ ! "$RELEASES_R2_ACCOUNT_ID" =~ ^[0-9a-f]{32}$ || ! "$RELEASES_R2_BUCKET" =~ ^[a-z0-9][a-z0-9-]{1,61}[a-z0-9]$ ]]; then
    echo "::error::RELEASES_R2_ACCOUNT_ID or RELEASES_R2_BUCKET is not a Cloudflare account ID or R2 bucket name." >&2
    exit 1
  fi
}

fetch_manifests() {
  local dir="$1"
  require_binaries
  has_manifests || return 0
  require_r2
  local name version binary key url manifest_code sig_code rows
  rows="$(complete_rows manifest_rows '.manifestObjectKey != ""')" || exit 1
  while IFS=$'\t' read -r -u 3 name version binary key url; do
    mkdir -p "$dir/$name"
    rm -f "$dir/$name/current.json" "$dir/$name/current.json.sig"
    manifest_code="$(r2_get "$key" "$dir/$name/current.json")"
    sig_code="$(r2_get "$key.sig" "$dir/$name/current.json.sig")"
    if [[ "$manifest_code" == 404 && "$sig_code" == 404 ]]; then
      # The first release starts an empty manifest.
      rm -f "$dir/$name/current.json" "$dir/$name/current.json.sig"
      echo "::notice::$key does not exist yet; $name@$version starts a new manifest."
    elif [[ "$manifest_code" != 200 || "$sig_code" != 200 ]]; then
      echo "::error::The releases bucket has only one of $key and $key.sig (HTTP $manifest_code and $sig_code). Restore both before a new release." >&2
      exit 1
    fi
  done 3<<< "$rows"
}

# Returns success when `prepare-manifests` marked the binary as superseded.
is_superseded() {
  [[ -f "$1/$2/superseded" ]]
}

# The exit status of `add-release` for a release that is older than one that
# the verified current manifest lists.
readonly newer_release_status=3

prepare_manifests() {
  local dir="$1" assets="$2"
  require_binaries
  has_manifests || return 0
  require_env REPOSITORY
  local name version binary key url args status rows
  rows="$(complete_rows manifest_rows '.manifestObjectKey != ""')" || exit 1
  while IFS=$'\t' read -r -u 3 name version binary key url; do
    mkdir -p "$dir/$name"
    rm -f "$dir/$name/superseded"
    args=(add-release --version "$version" --binary "$binary" --platforms "$(field_of "$name" platforms)"
      --artifacts "$assets/$name" --url-prefix "https://github.com/$REPOSITORY/releases/download/$name%40$version"
      --out "$dir/$name/manifest.json")
    if [[ "$name" == ownsand-agent ]]; then
      case "${OWNSAND_INSTALLERS:-}" in
        true) args+=(--installers) ;;
        macos) args+=(--macos-installer) ;;
      esac
    fi
    if [[ -f "$dir/$name/current.json" ]]; then
      args+=(--current "$dir/$name/current.json" --current-signature "$dir/$name/current.json.sig")
    fi
    status=0
    run_manifest_tool "${args[@]}" || status=$?
    (( status != 0 )) || continue
    # A newer agent release must not stop the publication of the binaries
    # that have no update manifest, whose tags already exist. Without such a
    # binary there is nothing else to publish, so the job fails.
    if (( status != newer_release_status )) ||
      ! jq -e 'any(.[]; .manifestObjectKey == "")' <<< "$BINARIES" > /dev/null; then
      exit "$status"
    fi
    rm -f "$dir/$name/manifest.json" "$dir/$name/manifest.json.sig"
    : > "$dir/$name/superseded"
    echo "::warning::$key lists a version newer than $name@$version. Its manifest and GitHub Release stay unchanged; the other binaries are published."
  done 3<<< "$rows"
}

sign_manifests() {
  local dir="$1"
  require_binaries
  has_manifests || return 0
  require_env OWNSAND_AGENT_RELEASE_SIGNING_KEY
  local name version binary key url rows
  rows="$(complete_rows manifest_rows '.manifestObjectKey != ""')" || exit 1
  while IFS=$'\t' read -r -u 3 name version binary key url; do
    is_superseded "$dir" "$name" && continue
    run_manifest_tool sign --manifest "$dir/$name/manifest.json" --out "$dir/$name/manifest.json.sig"
    run_manifest_tool verify --manifest "$dir/$name/manifest.json" --signature "$dir/$name/manifest.json.sig"
  done 3<<< "$rows"
}

# Uploads the signed manifest of one binary, then its signature, and checks
# both public URLs.
upload_manifest() {
  local dir="$1" name="$2" version="$3" key="$4" url="$5"
  local file suffix public public_url code curl_status reason public_available
  if is_superseded "$dir" "$name"; then
    echo "- $name@$version: not uploaded, \`$url\` lists a newer version" >> "$summary"
    return 0
  fi
  for file in manifest.json manifest.json.sig; do
    if [[ ! -s "$dir/$name/$file" ]]; then
      echo "::error::$dir/$name/$file is missing; run prepare-manifests and sign-manifests first." >&2
      exit 1
    fi
  done
  # The manifest first, then its signature: an agent that reads between
  # the two uploads fails verification and retries with a later update.
  r2_put "$key" "$dir/$name/manifest.json" application/json || return 1
  r2_put "$key.sig" "$dir/$name/manifest.json.sig" text/plain || return 1
  # The updater needs both objects. Public failures only warn because the
  # uploads succeeded and the CDN can still serve an older response.
  public="$(mktemp)"
  public_available=true
  for suffix in "" .sig; do
    public_url="$url$suffix"
    : > "$public"
    curl_status=0
    code="$(curl -q -sS --retry 3 -H "Cache-Control: no-cache" -o "$public" -w '%{http_code}' "$public_url" < /dev/null)" || curl_status=$?
    if (( curl_status != 0 )); then
      reason="Public response unavailable (curl exit $curl_status)."
    elif [[ "$code" != 200 ]]; then
      reason="Public response unavailable (HTTP $code)."
    elif ! cmp -s "$public" "$dir/$name/manifest.json$suffix"; then
      reason="Public response bytes do not match the uploaded file."
    else
      continue
    fi
    public_available=false
    echo "::warning::$public_url: $reason Check the custom domain of the releases bucket."
    echo "- $name@$version: \`$public_url\` $reason" >> "$summary"
  done
  rm -f "$public"
  if [[ "$public_available" == true ]]; then
    echo "- $name@$version: \`$url\` and \`$url.sig\` serve the new manifest and signature" >> "$summary"
  fi
}

upload_manifests() {
  local dir="$1"
  require_binaries
  has_manifests || return 0
  require_r2
  local name version binary key url rows
  rows="$(complete_rows manifest_rows '.manifestObjectKey != ""')" || exit 1
  echo "## Release manifests" >> "$summary"
  while IFS=$'\t' read -r -u 3 name version binary key url; do
    upload_manifest "$dir" "$name" "$version" "$key" "$url"
  done 3<<< "$rows"
}

# The publication step of the workflow. Publishes the binaries one by one in
# plan order, which lists a binary after its `deploy.needs` prerequisites: the
# GitHub Release of a binary, then its signed manifest, and only then the
# release of the next binary. A failed manifest upload therefore stops the run
# before a dependent binary becomes public. Every check against the signed
# manifests, the tags and the existing assets runs before the first write, as
# in `github_releases`, and the R2 secrets are required before it too. The
# workflow stores the signed manifests before this step, so that a recovery
# copy exists before the first R2 upload.
publish_binaries() {
  local assets="$1" manifests="$2"
  require_binaries
  require_env REPOSITORY SHA GH_TOKEN
  if has_manifests; then
    require_r2
  fi
  echo "## Binary releases" >> "$summary"
  local -A listed=() release_json=() existing_assets=() asset_files=()
  check_release_assets "$assets" "$manifests"
  local name version dir binary key url rows
  rows="$(complete_rows binary_rows true)" || exit 1
  while IFS=$'\t' read -r -u 3 name version dir binary; do
    publish_release "$name" "$version" "$dir" "$manifests"
    key="$(field_of "$name" manifestObjectKey)"
    # A binary without an update manifest, such as the CLI, has nothing to upload.
    [[ -n "$key" ]] || continue
    url="$(field_of "$name" manifestPublicUrl)"
    upload_manifest "$manifests" "$name" "$version" "$key" "$url"
  done 3<<< "$rows"
}

command="${1:-}"
case "$command" in
  build | sign-macos | assemble | prepare-manifests | github-releases | publish) (( $# == 3 )) || usage ;;
  build-manifest-tool | fetch-manifests | sign-manifests | upload-manifests) (( $# == 2 )) || usage ;;
  has-manifests) (( $# == 1 )) || usage ;;
  *) usage ;;
esac

# The macOS runner provides Bash 3.2 for `build cgo` and `sign-macos`.
# Keep the Bash 4.4 minimum for the Linux jobs, which use newer array
# features and `mapfile` in their release helpers.
if [[ "$command" != sign-macos && ( "$command" != build || "$2" != cgo ) ]] &&
  (( BASH_VERSINFO[0] < 4 || (BASH_VERSINFO[0] == 4 && BASH_VERSINFO[1] < 4) )); then
  echo "::error::$0 needs Bash 4.4 or newer, not $BASH_VERSION." >&2
  exit 2
fi

case "$command" in
  build) build "$2" "$3" ;;
  build-manifest-tool) build_manifest_tool "$2" ;;
  sign-macos) sign_macos "$2" "$3" ;;
  assemble) assemble "$2" "$3" ;;
  github-releases) github_releases "$2" "$3" ;;
  publish) publish_binaries "$2" "$3" ;;
  fetch-manifests) fetch_manifests "$2" ;;
  prepare-manifests) prepare_manifests "$2" "$3" ;;
  sign-manifests) sign_manifests "$2" ;;
  upload-manifests) upload_manifests "$2" ;;
  has-manifests) report_has_manifests ;;
esac
