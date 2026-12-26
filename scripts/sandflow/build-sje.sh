#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
# Build on the native Ubuntu runner for each Linux guest architecture.
set -euo pipefail

case "${1:-}:$(uname -sm)" in
    "amd64:Linux x86_64") target=x86_64-unknown-linux-musl ;;
    "arm64:Linux aarch64") target=aarch64-unknown-linux-musl ;;
    *) echo "SJE needs a native Linux amd64 or arm64 builder" >&2; exit 1 ;;
esac
out="$(realpath -m "${2:?output directory is required}")"
mkdir -p "$out/licenses"
script_dir="$(cd "$(dirname "$0")" && pwd)"
work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT
revision=e175c4254beacec3682b57f94cbbbc8304251822
digest=252261074512218cb56068e11544428c76918125b7f8d086db185880a40c103f
curl --fail --silent --show-error --retry 3 \
    "https://codeload.github.com/swc-project/sje/tar.gz/$revision" -o "$work/source.tgz"
printf '%s  %s\n' "$digest" "$work/source.tgz" | sha256sum --check
mkdir "$work/sje"
tar -xzf "$work/source.tgz" -C "$work/sje" --strip-components=1
cd "$work/sje"

rustup toolchain install 1.100.0 --profile minimal --target "$target"
export RUSTUP_TOOLCHAIN=1.100.0 CARGO_TARGET_DIR="$work/target"
export CC=musl-gcc
cargo build --release --locked --target "$target" -p sje
install -m755 "$CARGO_TARGET_DIR/$target/release/sje" "$out/sje"
readelf -l "$out/sje" > "$work/elf"
if grep -q INTERP "$work/elf"; then
    echo "SJE must be statically linked" >&2
    exit 1
fi
printf '%s\n' 'async function probe(x: number) { return await Promise.resolve(x) }' \
    'probe(42).then(v => console.log(v))' > "$work/test.ts"
test "$("$out/sje" run "$work/test.ts")" = 42

cargo metadata --locked --format-version 1 --filter-platform "$target" > "$work/metadata.json"
cargo tree --locked -p sje --target "$target" --edges normal,build --prefix none > "$work/deps"
python3 "$script_dir/sje-notices.py" "$work" "$out"
printf '%s\n' "https://github.com/swc-project/sje/tree/$revision" > "$out/licenses/UPSTREAM"
rustdoc="$(rustc --print sysroot)/share/doc/rust"
cp -R "$rustdoc/licenses" "$out/licenses/rust"
cp "$rustdoc/COPYRIGHT-library.html" "$out/licenses/rust/"
cp /usr/share/doc/musl/copyright "$out/licenses/musl-copyright"
