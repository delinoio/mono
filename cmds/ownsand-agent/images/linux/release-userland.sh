#!/usr/bin/env bash
# SPDX-License-Identifier: FSL-1.1-ALv2
#
# Runs in a clean native Debian build container with read-only inputs.
# Only the selected OS directories enter the guest. Docker mounts its own
# resolver and host identity in /etc, which must be replaced before mkfs.
set -euo pipefail
export DEBIAN_FRONTEND=noninteractive
sed -i 's/^Types: deb$/Types: deb deb-src/' /etc/apt/sources.list.d/debian.sources
apt-get update -qq
apt-get -y -qq --no-install-recommends dist-upgrade
apt-get -y -qq --no-install-recommends install \
  ca-certificates curl git libstdc++6 procps e2fsprogs
mkdir /out/debian
trap 'chown -R --reference=/out /out/debian' EXIT
(
  cd /out/debian
  dpkg-query -W -f='${source:Package}=${source:Version}\n' | sort -u >packages.txt
  xargs -r apt-get --only-source --download-only -q source <packages.txt
  test -s packages.txt
  compgen -G '*.dsc' >/dev/null
)
apt-get clean
rm -rf -- /var/lib/apt/lists/*
root=/work/rootfs
mkdir -p "$root"/{dev,home,proc,root,run,sys,tmp,var/lib/ownsand-guest}
chmod 0700 "$root/root"
chmod 1777 "$root/tmp"
cp -a /bin /etc /lib /sbin /usr /var "$root/"
if [[ -L /lib64 ]]; then cp -a /lib64 "$root/"; fi
: >"$root/etc/resolv.conf"
: >"$root/etc/machine-id"
printf 'sandbox\n' >"$root/etc/hostname"
printf '127.0.0.1 localhost sandbox\n::1 localhost\n' >"$root/etc/hosts"
install -m 0755 /input/ownsand-guest "$root/usr/sbin/ownsand-guest"
ln -s ownsand-guest "$root/usr/sbin/init"
install -D -m 0755 /input/sje "$root/usr/local/bin/sje"
mkdir -p "$root/usr/share/licenses"
cp -a /input/licenses/. "$root/usr/share/licenses/"
chroot "$root" /bin/sh -ec 'test -x /sbin/init && test -s /etc/ssl/certs/ca-certificates.crt && git --version'
chroot "$root" /usr/local/bin/sje -e '1+1'
truncate -s 1G /out/rootfs.ext4
mkfs.ext4 -q -F -d "$root" /out/rootfs.ext4
e2fsck -fn /out/rootfs.ext4
