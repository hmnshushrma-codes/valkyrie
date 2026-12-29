#!/usr/bin/env bash
# Creates small FAT32 and exFAT disk images and mounts them, for TestOnVolumes
# and TestTokenFileOnVolumes. Usage: volumes-macos.sh up|down DIR
# "up" prints VALKYRIE_TEST_VOLUMES=... and appends it to $GITHUB_ENV in CI.
# Exits non-zero if a volume cannot be created or is not the expected type.
set -euo pipefail
cmd=${1:?up or down}; dir=${2:?folder for images}
mkdir -p "$dir"
dir=$(cd "$dir" && pwd -P)
case "$cmd" in
up)
  vols=()
  for fs in FAT32 ExFAT; do
    name="vk$(echo "$fs" | tr '[:upper:]' '[:lower:]')"
    img="$dir/$name.dmg"; mnt="$dir/$name"
    rm -f "$img"; mkdir -p "$mnt"
    hdiutil create -quiet -size 128m -fs "$( [ "$fs" = FAT32 ] && echo 'MS-DOS FAT32' || echo ExFAT )" -volname "$(echo "$name" | tr '[:lower:]' '[:upper:]')" "$img"
    hdiutil attach -quiet -nobrowse -mountpoint "$mnt" "$img"
    got=$(diskutil info "$mnt" | awk -F: '/Type \(Bundle\)/ {gsub(/ /,"",$2); print $2}')
    want=$( [ "$fs" = FAT32 ] && echo msdos || echo exfat )
    if [ "$got" != "$want" ]; then echo "volume at $mnt is '$got', expected '$want'" >&2; exit 1; fi
    mkdir -p "$mnt/vktest"
    vols+=("$mnt/vktest")
  done
  line="VALKYRIE_TEST_VOLUMES=$(IFS=:; echo "${vols[*]}")"
  echo "$line"
  if [ -n "${GITHUB_ENV:-}" ]; then echo "$line" >> "$GITHUB_ENV"; fi
  ;;
down)
  for name in vkfat32 vkexfat; do
    [ -d "$dir/$name" ] && hdiutil detach -quiet -force "$dir/$name" 2>/dev/null || true
    rm -f "$dir/$name.dmg"
  done
  ;;
*) echo "usage: $0 up|down DIR" >&2; exit 2 ;;
esac
