#!/usr/bin/env bash
# Creates small FAT32 and exFAT images on loop devices and mounts them for the
# current user, for TestOnVolumes and TestTokenFileOnVolumes. Needs sudo.
# Usage: volumes-linux.sh up|down DIR
# "up" prints VALKYRIE_TEST_VOLUMES=... and appends it to $GITHUB_ENV in CI.
# Exits non-zero if a volume cannot be created or is not the expected type.
set -euo pipefail
cmd=${1:?up or down}; dir=${2:?folder for images}
mkdir -p "$dir"
dir=$(cd "$dir" && pwd -P)
case "$cmd" in
up)
  need=()
  command -v mkfs.vfat  >/dev/null || need+=(dosfstools)
  command -v mkfs.exfat >/dev/null || need+=(exfatprogs)
  if [ ${#need[@]} -gt 0 ]; then
    sudo apt-get update -qq && sudo apt-get install -y -qq "${need[@]}"
  fi
  vols=()
  for fs in vfat exfat; do
    img="$dir/vk$fs.img"; mnt="$dir/vk$fs"
    rm -f "$img"; mkdir -p "$mnt"
    truncate -s 128M "$img"
    if [ "$fs" = vfat ]; then mkfs.vfat -F 32 -n VKFAT "$img" >/dev/null; else mkfs.exfat -n VKEXFAT "$img" >/dev/null; fi
    sudo mount -o "loop,uid=$(id -u),gid=$(id -g)" -t "$fs" "$img" "$mnt"
    got=$(findmnt -no FSTYPE --target "$mnt")
    if [ "$got" != "$fs" ]; then echo "volume at $mnt is '$got', expected '$fs'" >&2; exit 1; fi
    mkdir -p "$mnt/vktest"
    vols+=("$mnt/vktest")
  done
  line="VALKYRIE_TEST_VOLUMES=$(IFS=:; echo "${vols[*]}")"
  echo "$line"
  if [ -n "${GITHUB_ENV:-}" ]; then echo "$line" >> "$GITHUB_ENV"; fi
  ;;
down)
  for fs in vfat exfat; do
    mountpoint -q "$dir/vk$fs" 2>/dev/null && sudo umount "$dir/vk$fs" || true
    rm -f "$dir/vk$fs.img"
  done
  ;;
*) echo "usage: $0 up|down DIR" >&2; exit 2 ;;
esac
