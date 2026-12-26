#!/usr/bin/env bash
# SPDX-License-Identifier: FSL-1.1-ALv2
set -euo pipefail
root="${1:?staged guest root required}"

# Git opens /dev/null read-write. Until the guest mounts devtmpfs at boot,
# these probes only need an empty file. Remove it before building the image.
[[ ! -e "$root/dev/null" && ! -e "$root/tmp/probe.ts" ]]
trap 'rm -f -- "$root/dev/null" "$root/tmp/probe.ts"' EXIT
: >"$root/dev/null"
chroot "$root" /bin/sh -ec 'test -x /sbin/init && test -s /etc/ssl/certs/ca-certificates.crt && git --version'
printf '%s\n' 'const answer: number = 40 + 2; console.log(answer)' >"$root/tmp/probe.ts"
answer="$(chroot "$root" /usr/local/bin/sje run /tmp/probe.ts)"
[[ "$answer" == 42 ]]
