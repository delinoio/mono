#!/bin/sh
# SPDX-License-Identifier: Apache-2.0
#
# Stands for the byoa command in the unit tests. A test makes a symbolic link
# to this file, and the name of the link selects the behavior. A test must not
# write a new script instead: another test thread that starts a process at the
# same moment keeps the script open for writing, and Linux then refuses to run
# it (ETXTBSY).
case "$0" in
*/exit)
  echo last
  exit 3
  ;;
*)
  echo "$*"
  echo log >&2
  exec cat
  ;;
esac
