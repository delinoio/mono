#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
#
# Generate and check the repository protobuf schemas under protos/ with a
# pinned buf CLI. The owning contract is docs/protos-ownsand-api-contract.md.
#
# Usage:
#   scripts/protos.sh generate          Format the schemas and regenerate the
#                                       committed Go and TypeScript bindings.
#   scripts/protos.sh check             Lint, check formatting and fail when
#                                       the committed Go or TypeScript
#                                       bindings differ from the generated
#                                       output.
#   scripts/protos.sh breaking <base>   Fail on breaking schema changes
#                                       against the Git revision <base>.
set -euo pipefail

# Exact tool versions. protoc-gen-go and protoc-gen-connect-go are pinned in
# protos/buf.gen.yaml; protoc-gen-es is pinned in the package.json of each
# TypeScript package listed in ts_targets below.
readonly BUF_MODULE="github.com/bufbuild/buf/cmd/buf"
readonly BUF_VERSION="v1.72.0"

# Resolve a relative TMPDIR against the invocation directory before any other
# command runs. buf() starts Go from the protos directory, and Go creates its
# work directory under TMPDIR, so a relative TMPDIR that is valid here would
# name another (usually missing) directory there. A value that is not an
# existing directory stays unchanged, so mktemp and Go report their own
# diagnostics for it.
if [[ -n "${TMPDIR:-}" && "$TMPDIR" != /* && ! "$TMPDIR" =~ ^[A-Za-z]:[\\/] ]]; then
  if resolved_tmpdir="$(cd -- "$TMPDIR" 2>/dev/null && pwd -P)"; then
    export TMPDIR="$resolved_tmpdir"
  fi
  unset resolved_tmpdir
fi

root="$(git rev-parse --show-toplevel)"
readonly root
readonly protos_dir="$root/protos"
# TypeScript targets: schema paths under protos/. Each schema path is also
# the directory of a workspace package that owns its template `buf.gen.yaml`,
# its pinned protoc-gen-es and the generated `*_pb.ts` bindings next to the
# schemas.
# - delino/ownsand: @delino/ownsand-protos
#   (docs/protos-ownsand-api-contract.md).
# - delino/accounts: @delino/accounts-protos
#   (docs/protos-accounts-api-contract.md).
# - delino/gateway: @delino/gateway-protos (docs/protos-delino-gateway-contract.md).
# - delino/sandrun: @delino/sandrun-protos (docs/protos-sandrun-api-contract.md).
# - delino/sandcrew: @delino/sandcrew-protos
#   (docs/protos-sandcrew-api-contract.md).
# - delino/byoa: @delino/byoa-protocol (docs/protos-byoa-contract.md).
# - delino/sandflow: @delino/sandflow-protos (docs/protos-sandflow-api-contract.md).
# - delino/lino: @delino/lino-protos (docs/protos-lino-api-contract.md).
readonly ts_targets=(
  "delino/ownsand"
  "delino/accounts"
  "delino/gateway"
  "delino/sandrun"
  "delino/sandcrew"
  "delino/byoa"
  "delino/sandflow"
  "delino/lino"
)

# The scratch directory that the EXIT trap removes. It is a script-global
# because the functions that create it exit the script directly, and the trap
# runs after their locals are gone. The trap text never contains the path, so
# a temporary path with spaces, quotes or other shell metacharacters is safe.
scratch_dir=""
# Set to 1 when a failed rollback leaves the original bindings only in the
# backup tree inside scratch_dir. The EXIT trap then keeps scratch_dir so the
# user can recover them.
keep_scratch=0
# The directory that guards `generate` against a concurrent run in the same
# checkout. It is empty until this process creates it or takes it over, so the
# EXIT trap never removes a lock that another run owns.
lock_dir=""
# Publication state of `generate`. publication_active is 1 from the first
# deletion of a committed binding until the last staged file is written or a
# rollback has finished, so the EXIT trap knows that the working files are
# only partly published and must be restored. publication_backup is the
# backup tree, publication_stage is the directory with the staged files, and
# publication_targets lists the targets whose replacement has started.
publication_active=0
publication_backup=""
publication_stage=""
publication_targets=()

# Restores every target whose replacement has started from the backup tree,
# including the target that was only partly written. It tries every target
# even after an error, prints a diagnostic for each target that it cannot
# restore, and returns nonzero when any restore failed.
rollback_publication() {
  local schemas status=0
  # The expansion form keeps an empty array valid under `set -u` in Bash 3.2.
  for schemas in ${publication_targets[@]+"${publication_targets[@]}"}; do
    if ! restore_bindings "$publication_stage/$schemas" "$publication_backup"; then
      echo "protos: cannot restore every committed binding of $schemas; run git status" >&2
      status=1
    fi
  done
  return "$status"
}

# Keeps the scratch directory after a failed rollback: the backup tree in it
# is the only copy of the committed bindings that could not be restored, and a
# Git checkout cannot bring back local edits.
retain_publication_backup() {
  keep_scratch=1
  echo "protos: recovery files kept at: $publication_backup (copy the files below it into the repository root with the same relative paths)" >&2
}

cleanup() {
  local status=$?
  if [[ "$publication_active" -eq 1 ]]; then
    # The script stops while it writes the bindings: a signal that the traps
    # below turn into an exit, or an exit that a failed command causes. The
    # working files are partly replaced, so restore them before the scratch
    # directory with the backup goes. Ignore further signals, because an
    # interrupted restore would leave the same partly replaced files.
    trap '' HUP INT TERM
    publication_active=0
    echo "protos: stopped while writing the generated bindings; restoring the committed bindings" >&2
    if ! rollback_publication; then
      retain_publication_backup
    fi
    # A stopped publication never counts as a success.
    if [[ "$status" -eq 0 ]]; then
      status=1
    fi
  fi
  if [[ -n "$scratch_dir" && "$keep_scratch" -eq 0 ]]; then
    # macOS rm -rf tries to read even an empty directory. If the initial
    # cd failed for lack of permission, rmdir can still remove that empty
    # directory. Keep this until rm can remove unreadable empty directories.
    rmdir -- "$scratch_dir" 2>/dev/null || rm -rf -- "$scratch_dir"
  fi
  if [[ -n "$lock_dir" ]]; then
    release_generate_lock
  fi
  exit "$status"
}
trap cleanup EXIT
# Turns the termination signals into an orderly exit so that the EXIT trap runs
# its restore while the shell still decides what happens. Bash runs these traps
# only after the foreground command returns.
exit_on_signals() {
  trap 'exit 129' HUP
  trap 'exit 130' INT
  trap 'exit 143' TERM
}
exit_on_signals

# Sets lock_owner to the PID that holds the lock directory $1 (empty when the
# directory does not record one) and lock_generation to the number of the next
# takeover. The `pid` file records the process that created the lock. A takeover
# from a dead owner is a symbolic link named `takeover.<number>.<dead PID>` whose
# target is the PID of the new owner. The links form a chain from the `pid` file,
# and the last link names the current owner.
read_lock_owner() {
  local dir="$1"
  lock_owner="$(cat -- "$dir/pid" 2>/dev/null || true)"
  lock_generation=1
  while [[ -L "$dir/takeover.$lock_generation.$lock_owner" ]]; do
    lock_owner="$(readlink "$dir/takeover.$lock_generation.$lock_owner" 2>/dev/null || true)"
    lock_generation=$((lock_generation + 1))
  done
}

# Prints a token that identifies the running process $1 together with its start
# time, or nothing when the token cannot be read. The token starts with the
# method that produced it (`proc` or `ps`), so a caller never compares tokens of
# two methods. The tokens of one process do not change while it runs, and the
# operating system gives a new process that reuses the PID a different start
# time.
process_start_token() {
  local pid="$1" stat start out
  local -a fields
  if [[ -r "/proc/$pid/stat" ]]; then
    # Linux. The command name in field 2 can hold spaces and parentheses, so
    # drop everything up to the last ") "; field 22 (start time in clock ticks
    # since boot) is then the 20th word.
    { read -r stat < "/proc/$pid/stat"; } 2>/dev/null || stat=""
    stat="${stat##*) }"
    read -r -a fields <<< "$stat" || true
    start="${fields[19]:-}"
    if [[ "$start" =~ ^[0-9]+$ ]]; then
      echo "proc:$start"
    fi
    return 0
  fi
  # macOS, BSD and other systems without /proc. ps prints lstart in the time
  # zone of the caller, so the zone is pinned: two runs with different TZ
  # values must produce the same token for one process.
  out="$(TZ=UTC LC_ALL=C ps -o lstart= -p "$pid" 2>/dev/null || true)"
  out="${out#"${out%%[![:space:]]*}"}"
  out="${out%"${out##*[![:space:]]}"}"
  if [[ -n "$out" ]]; then
    echo "ps:$out"
  fi
  return 0
}

# Records which process started the owner at chain position $2 of the lock
# directory $1: the token of this process in the file `start.<position>`. A
# live process that has the owner's PID but another start time is then not the
# owner. This is a PID that the system reused after the owner exited. The write
# is best effort: a lock without the file keeps the decision by PID alone.
record_owner_identity() {
  local dir="$1" position="$2" token
  token="$(process_start_token "$$")"
  if [[ -n "$token" ]]; then
    echo "$token" > "$dir/start.$position" 2>/dev/null || true
  fi
  return 0
}

# Succeeds unless no process has the PID $1. `kill -0` fails both then (ESRCH)
# and when the process runs but this user may not signal it (EPERM), for example
# a run of another user in a shared checkout. Only the error text tells the two
# apart, so it is read in the C locale. Every failure other than ESRCH counts as
# an existing process: the user can remove a lock that stays held, but two runs
# that publish at the same time can lose bindings.
process_exists() {
  local pid="$1" failure
  if failure="$(LC_ALL=C; kill -0 "$pid" 2>&1)"; then
    return 0
  fi
  [[ "$failure" != *"No such process"* ]]
}

# Succeeds when the process $1 is the running owner at chain position $3 of the
# lock directory $2. A process that is not running is no owner. A running
# process whose start time differs from the recorded one reuses the PID of an
# owner that has exited, so it is no owner either. The owner counts as running
# whenever the identity is unknown: no record (a lock from an older version of
# this script or an owner that stopped before it wrote the record), a token
# that cannot be read now, or tokens of two methods.
lock_owner_running() {
  local pid="$1" dir="$2" position="$3" recorded="" current
  process_exists "$pid" || return 1
  { read -r recorded < "$dir/start.$position"; } 2>/dev/null || recorded=""
  if [[ -z "$recorded" ]]; then
    return 0
  fi
  current="$(process_start_token "$pid")"
  if [[ -z "$current" || "${current%%:*}" != "${recorded%%:*}" ]]; then
    return 0
  fi
  if [[ "$current" == "$recorded" ]]; then
    return 0
  fi
  echo "protos: lock owner pid $pid is a different process now (started $current, recorded $recorded); treating the lock as stale" >&2
  return 1
}

# Takes the per-checkout lock for `generate`. Two overlapping runs would
# otherwise delete and restore the same bindings, so the run that fails could
# roll back the files that the other run just published. The lock is a
# directory in the Git directory of this checkout (a linked worktree has its
# own), created with mkdir because mkdir is atomic and portable, unlike flock.
# A lock whose owner is gone is stale, and so is a lock whose owner PID now
# belongs to a process with another start time (a reused PID). A run takes it
# over without removing the directory: it creates the next takeover link, which
# fails when another run created it first, so only one run can succeed a given
# owner. A run that dies
# after its takeover is a dead owner too, and the next run succeeds it.
take_generate_lock() {
  local dir git_dir previous claim position
  git_dir="$(git -C "$root" rev-parse --absolute-git-dir)" || return 1
  dir="$git_dir/protos-generate.lock"
  # A signal to the whole process group must not end mkdir after it created the
  # directory, because this run would then not know that it owns the lock.
  if (trap '' HUP INT TERM && exec mkdir -- "$dir") 2>/dev/null; then
    # The identity goes first, so a run that reads the owner finds it.
    record_owner_identity "$dir" 1
    if ! echo "$$" > "$dir/pid"; then
      rm -rf -- "$dir"
      return 1
    fi
    lock_dir="$dir"
    return 0
  fi
  read_lock_owner "$dir"
  if [[ "$lock_owner" =~ ^[0-9]+$ ]] && ! lock_owner_running "$lock_owner" "$dir" "$lock_generation"; then
    previous="$lock_owner"
    position="$lock_generation"
    claim="$dir/takeover.$lock_generation.$previous"
    # Like mkdir above, ln must finish when the signal reaches the whole group.
    if (trap '' HUP INT TERM && exec ln -s "$$" "$claim") 2>/dev/null; then
      # The lock can be released and created again after the read above. The
      # link then belongs to no chain, so take the lock only when the chain
      # still ends at this process. The owner check covers a reused PID.
      read_lock_owner "$dir"
      if [[ "$lock_owner" == "$$" ]] && ! lock_owner_running "$previous" "$dir" "$position"; then
        record_owner_identity "$dir" "$lock_generation"
        lock_dir="$dir"
        return 0
      fi
      rm -f -- "$claim"
    fi
    # Name the run that won in the diagnostic.
    read_lock_owner "$dir"
  fi
  echo "protos: another scripts/protos.sh generate is running (lock: $dir${lock_owner:+, pid $lock_owner}); wait for it, or remove the lock directory when no run is active" >&2
  return 1
}

# The exit status for a termination signal that arrived while this run took the
# lock. It is 0 when none arrived.
deferred_signal_status=0

# Takes the lock with the termination signals deferred. An exit between the
# creation of the lock directory and the assignment of lock_dir would leave a
# lock without an owner, which every later run treats as held. The signals are
# therefore only recorded until lock_dir and the owner are set. The script then
# exits with the recorded status, and the EXIT trap releases the lock.
acquire_generate_lock() {
  local status=0
  trap 'deferred_signal_status=129' HUP
  trap 'deferred_signal_status=130' INT
  trap 'deferred_signal_status=143' TERM
  take_generate_lock || status=$?
  exit_on_signals
  if [[ "$deferred_signal_status" -ne 0 ]]; then
    exit "$deferred_signal_status"
  fi
  return "$status"
}

# Removes the lock only while it records this process. The rename takes the
# whole lock away in one step, so that another run never reads a partly removed
# lock and mistakes an earlier dead owner for the current one.
release_generate_lock() {
  local released="$lock_dir.released.$$"
  read_lock_owner "$lock_dir"
  if [[ "$lock_owner" == "$$" ]] && mv -- "$lock_dir" "$released"; then
    rm -rf -- "$released"
  fi
}

buf() {
  (cd "$protos_dir" && go run "${BUF_MODULE}@${BUF_VERSION}" "$@")
}

# The template and plugin come from the package that owns the schemas.
buf_generate_ts() {
  local schemas="$1" out="$2"
  local package="$protos_dir/$schemas"
  local plugin_bin="$package/node_modules/.bin"
  if [[ ! -x "$plugin_bin/protoc-gen-es" ]]; then
    echo "protos: $plugin_bin/protoc-gen-es is missing; run pnpm install at the repository root" >&2
    exit 1
  fi
  PATH="$plugin_bin:$PATH" buf generate --template "$package/buf.gen.yaml" --path "$schemas" --output "$out"
}

# List generated paths relative to $1. When $2 names a TypeScript target,
# restrict the listing to that package and skip its node_modules and dist.
list_bindings() {
  local dir="$1" schemas="$2"
  if [[ -z "$schemas" ]]; then
    (cd "$dir" && find protos -type f \( -name '*.pb.go' -o -name '*.connect.go' \) | LC_ALL=C sort)
  else
    local package="protos/$schemas"
    if [[ -d "$dir/$package" ]]; then
      (cd "$dir" && find "$package" \( -name node_modules -o -name dist \) -prune -o -type f -name '*_pb.ts' -print | LC_ALL=C sort)
    fi
  fi
}

# Generate one target and save both checked lists, with repository-relative
# paths, for replacement or comparison.
stage_bindings() {
  local out="$1" target="$2" schemas="${3:-}"
  mkdir -p "$out/protos"
  if [[ -z "$schemas" ]]; then
    buf generate --output "$out/protos"
  else
    buf_generate_ts "$schemas" "$out/protos"
  fi

  if ! list_bindings "$root" "$schemas" > "$out.existing"; then
    echo "protos: cannot list existing $target" >&2
    exit 1
  fi
  if ! list_bindings "$out" "$schemas" > "$out.staged"; then
    echo "protos: cannot list staged $target" >&2
    exit 1
  fi
}

require_staged_bindings() {
  local out="$1" target="$2"
  if [[ ! -s "$out.staged" ]]; then
    echo "protos: no staged $target; the committed bindings are unchanged" >&2
    exit 1
  fi
}

# Copy every existing binding of the target $1 into the backup tree $2. It
# runs for all targets before the first deletion, so a failure here leaves the
# committed bindings untouched.
backup_bindings() {
  local out="$1" backup="$2" file
  while IFS= read -r file; do
    mkdir -p "$backup/$(dirname "$file")" || return 1
    cp -p "$root/$file" "$backup/$file" || return 1
  done < "$out.existing"
}

# Refuse to publish when a staged binding path of the target $1 is, or lies
# below, a symbolic link, or already exists as something other than a regular
# file, such as a directory. The listing of existing bindings only contains
# regular files, so the backup would skip a link or a directory. cp would then
# write through a link into its referent (or copy into a directory) and the
# rollback would delete the link itself, which loses it. It runs for all
# targets before the first deletion, and it names the offending path.
reject_non_file_targets() {
  local out="$1" file component path relative
  local -a parts
  while IFS= read -r file; do
    relative=""
    IFS=/ read -r -a parts <<< "$file"
    for component in "${parts[@]}"; do
      path="$root/$relative$component"
      if [[ -L "$path" ]]; then
        if [[ "$relative$component" == "$file" ]]; then
          echo "protos: refusing to write through the symlink at $relative$component; remove it and rerun scripts/protos.sh generate" >&2
        else
          echo "protos: refusing to write through the symlink at $relative$component (the parent of $file); remove it and rerun scripts/protos.sh generate" >&2
        fi
        return 1
      fi
      relative="$relative$component/"
    done
    if [[ -e "$root/$file" && ! -f "$root/$file" ]]; then
      echo "protos: refusing to replace non-file at $file; remove it and rerun scripts/protos.sh generate" >&2
      return 1
    fi
  done < "$out.staged"
}

# Replace the existing bindings of the target $1 with its staged bindings.
# Return nonzero on the first failed write so the caller can roll back.
replace_bindings() {
  local out="$1" file
  while IFS= read -r file; do
    rm -f -- "$root/$file" || return 1
  done < "$out.existing"
  while IFS= read -r file; do
    mkdir -p "$root/$(dirname "$file")" || return 1
    cp "$out/$file" "$root/$file" || return 1
  done < "$out.staged"
}

# Undo replace_bindings for the target $1: remove every staged file, including
# a partially written one, and put each backed-up binding back. It keeps going
# after an error so that it restores as many files as possible.
restore_bindings() {
  local out="$1" backup="$2" file status=0
  while IFS= read -r file; do
    rm -f -- "$root/$file" || status=1
  done < "$out.staged"
  while IFS= read -r file; do
    mkdir -p "$root/$(dirname "$file")" || status=1
    cp -p "$backup/$file" "$root/$file" || status=1
  done < "$out.existing"
  return "$status"
}

# Creates the scratch directory and stores its absolute path in scratch_dir.
# TMPDIR is already absolute when it named an existing directory at the start
# of the script, so mktemp prints an absolute path; the resolution below keeps
# the path absolute and physical in every other case.
make_scratch_dir() {
  local created resolved
  # macOS mktemp prefers the Darwin user directory over TMPDIR when it
  # builds its own template. Keep staging and recovery files under the
  # caller's TMPDIR on every platform that supports explicit templates.
  if [[ -n "${TMPDIR:-}" ]]; then
    created="$(mktemp -d -- "${TMPDIR%/}/protos.XXXXXXXXXX")" || return 1
  else
    created="$(mktemp -d)" || return 1
  fi
  # Register the directory for cleanup before resolving it, so a failure
  # below does not leave it behind. Resolve into a separate variable: a failed
  # command substitution yields an empty string, which would replace the
  # registered path and make cleanup skip the directory.
  scratch_dir="$created"
  resolved="$(cd -- "$created" && pwd -P)" || return 1
  scratch_dir="$resolved"
}

generate() {
  acquire_generate_lock || exit 1
  buf format --write
  make_scratch_dir
  local tmp="$scratch_dir"
  local schemas target

  # Validate every generator and file list before deleting any binding.
  stage_bindings "$tmp/go" "Go bindings"
  require_staged_bindings "$tmp/go" "Go bindings"
  for schemas in "${ts_targets[@]}"; do
    target="TypeScript bindings in protos/$schemas"
    stage_bindings "$tmp/$schemas" "$target" "$schemas"
    require_staged_bindings "$tmp/$schemas" "$target"
  done

  # Publish transactionally: keep a copy of every existing binding, and when
  # any write fails, or the script is stopped while it writes, restore all
  # targets (including the ones already replaced) so that the committed
  # bindings and local edits survive. The failed command has already reported
  # the original write error on stderr. The EXIT trap does the restore for a
  # stop (see cleanup), because the explicit branch below cannot run then.
  local backup="$tmp/backup" targets=("go")
  targets+=("${ts_targets[@]}")
  for schemas in "${targets[@]}"; do
    reject_non_file_targets "$tmp/$schemas" || exit 1
  done
  mkdir -p "$backup"
  for schemas in "${targets[@]}"; do
    if ! backup_bindings "$tmp/$schemas" "$backup"; then
      echo "protos: cannot back up the existing bindings; the committed bindings are unchanged" >&2
      exit 1
    fi
  done
  publication_backup="$backup"
  publication_stage="$tmp"
  publication_active=1
  for schemas in "${targets[@]}"; do
    publication_targets+=("$schemas")
    if ! replace_bindings "$tmp/$schemas"; then
      # Ignore further signals, as cleanup does, because an interrupted restore
      # would leave the same partly replaced files. publication_active stays 1
      # until the restore ends, so a stop before this line still restores.
      trap '' HUP INT TERM
      echo "protos: cannot write the generated bindings; restoring the committed bindings" >&2
      if ! rollback_publication; then
        retain_publication_backup
      fi
      # The restore ran here, so the EXIT trap must not repeat it.
      publication_active=0
      exit 1
    fi
  done
  publication_active=0
  echo "protos: regenerated Go and TypeScript bindings with buf ${BUF_VERSION}"
}

check_bindings() {
  local out="$1" target="$2"
  if ! diff -u "$out.existing" "$out.staged"; then
    echo "protos: the set of committed $target differs from the generated output; run scripts/protos.sh generate" >&2
    exit 1
  fi
  local file drift=0
  while IFS= read -r file; do
    # Git can write CRLF line endings when it checks out a text file.
    if ! diff -q --strip-trailing-cr -- "$root/$file" "$out/$file" >/dev/null; then
      echo "protos: committed binding differs from the generated output: $file" >&2
      drift=1
    fi
  done < "$out.staged"
  if [[ "$drift" -ne 0 ]]; then
    echo "protos: run scripts/protos.sh generate and commit the result" >&2
    exit 1
  fi
}

check() {
  buf lint
  if ! buf format --diff --exit-code; then
    echo "protos: schemas are not formatted; run scripts/protos.sh generate" >&2
    exit 1
  fi
  make_scratch_dir
  local tmp="$scratch_dir"
  local schemas target
  stage_bindings "$tmp/go" "Go bindings"
  require_staged_bindings "$tmp/go" "Go bindings"
  check_bindings "$tmp/go" "Go bindings"
  for schemas in "${ts_targets[@]}"; do
    target="TypeScript bindings in protos/$schemas"
    stage_bindings "$tmp/$schemas" "$target" "$schemas"
    require_staged_bindings "$tmp/$schemas" "$target"
    check_bindings "$tmp/$schemas" "$target"
  done
  echo "protos: lint, format and generated Go and TypeScript bindings are up to date"
}

# Only the first production release can drop the pre-release declarations.
# Match both blobs so a different edit to any listed file still goes to Buf.
# Remove this function and its call after all bases include the release list.
apply_production_removals() {
  local archived="$1" list="production-v1-removals.txt"
  local schema before after
  [[ -f "$protos_dir/$list" && ! -e "$archived/$list" ]] || return 0
  while read -r schema before after; do
    [[ "$schema" =~ ^delino/[a-z]+/v1/[a-z_]+\.proto$ ]] || return 1
    [[ -f "$archived/$schema" ]] || continue
    [[ "$(git hash-object --no-filters "$archived/$schema")" == "$before" ]] || continue
    if [[ "$after" == deleted ]]; then
      [[ ! -e "$protos_dir/$schema" ]] || continue
      rm -- "$archived/$schema"
    else
      [[ -f "$protos_dir/$schema" ]] || continue
      [[ "$(git hash-object --no-filters "$protos_dir/$schema")" == "$after" ]] || continue
      cp -- "$protos_dir/$schema" "$archived/$schema"
    fi
    echo "protos: accepted pre-production removals in $schema"
  done < "$protos_dir/$list"
}

breaking() {
  local base="${1:-}"
  if [[ -z "$base" ]]; then
    echo "protos: breaking needs a base revision" >&2
    exit 2
  fi
  if ! git -C "$root" cat-file -e "${base}^{commit}" 2>/dev/null; then
    echo "protos: base revision $base is not in this checkout" >&2
    exit 2
  fi
  if ! git -C "$root" cat-file -e "${base}:protos/buf.yaml" 2>/dev/null; then
    echo "protos: base revision $base has no protos/buf.yaml; nothing to compare"
    return 0
  fi
  # Only the schemas under protos/ are compared. A base from before the Gateway
  # schemas moved there would hide their breaking changes, so refuse it.
  if git -C "$root" cat-file -e "$base:oss/gateway/proto" 2>/dev/null; then
    echo "protos: base revision $base has the Gateway schemas in oss/gateway/proto; use a newer base" >&2
    exit 1
  fi
  # Extract the base schemas with git archive instead of a buf Git input,
  # because a buf Git input cannot read a linked worktree's `.git` file.
  make_scratch_dir
  local tmp="$scratch_dir"
  git -C "$root" archive --format=tar "$base" -- protos | tar -x -C "$tmp"
  apply_production_removals "$tmp/protos"
  buf breaking --against "$tmp/protos"
  echo "protos: no breaking changes against $base"
}

case "${1:-}" in
  generate) generate ;;
  check) check ;;
  breaking) breaking "${2:-}" ;;
  *)
    echo "usage: scripts/protos.sh generate | check | breaking <base>" >&2
    exit 2
    ;;
esac
