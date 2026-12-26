# SPDX-License-Identifier: Apache-2.0
# shellcheck shell=bash
#
# Sourced by scripts/ci/server-notices.sh and scripts/ci/release-binaries.sh.
#
# A Go module can hold third-party code with its own license file in a
# directory below the module root, for example `json/LICENSE` of
# github.com/go-jose/go-jose/v4. The module license does not cover that code,
# so the notices must also hold the file when the executable links a package
# of that directory or of a directory below it.

# Prints the NUL-terminated paths (./<directory>/<file>, relative to the module
# directory) of the license files in the directories between the module root
# and each linked package. It does not print the files of the module root.
#
# Usage: nested_license_files <module> <module-dir> <packages>
#   packages  a file with the lines <module> TAB <package-dir>.
nested_license_files() (
  set -euo pipefail
  module="$1"
  module_dir="$2"
  packages="$3"
  cd -- "$module_dir"
  dirs="$(awk -F '\t' -v module="$module" -v root="$module_dir/" '
    $1 == module && index($2, root) == 1 {
      dir = substr($2, length(root) + 1)
      while (dir != "") {
        print dir
        if (!sub(/\/[^\/]*$/, "", dir)) dir = ""
      }
    }' "$packages" | sort -u)"
  while IFS= read -r dir; do
    [[ -n "$dir" ]] || continue
    # A Go source file such as license.go is not a license text.
    find "./$dir" -maxdepth 1 -type f \( -iname 'licen[cs]e*' -o -iname 'copying*' -o -iname 'notice*' -o -iname 'patents*' \) ! -iname '*.go' -print0
  done <<< "$dirs"
)
