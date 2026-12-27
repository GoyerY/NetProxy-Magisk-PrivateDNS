#!/usr/bin/env sh
# 文件: .github/scripts/complete-module.sh
# 功能: 共用已压缩模块、平台 DEX 与 WebUI，仅完整版追加管理器 APK
# 用法: sh .github/scripts/complete-module.sh <模块包> <NetProxy.apk> <classes.dex> <Web 产物目录>
# 依赖: POSIX sh、7z、dirname、basename

set -eu

test "$#" -eq 4
module="$(CDPATH= cd -- "$(dirname -- "$1")" && pwd)/$(basename -- "$1")"
lite="${module%.zip}_lite.zip"
test ! -e "$lite"
apk_dir="$(CDPATH= cd -- "$(dirname -- "$2")" && pwd)"
test "$(basename -- "$2")" = NetProxy.apk
test -s "$module"
test -s "$apk_dir/NetProxy.apk"
test -s "$3"
stage="$(mktemp -d)"
trap 'rm -rf "$stage"' EXIT HUP INT TERM
mkdir "$stage/bin"
cp "$apk_dir/NetProxy.apk" "$stage/NetProxy.apk"
cp "$3" "$stage/bin/android-platform.dex"
sh "$(dirname -- "$0")/stage-web-panel.sh" "$4" "$stage/webroot"
(
  cd "$stage"
  7z a -tzip -mx=0 "$module" bin/android-platform.dex
  7z a -tzip -mm=XZ:d=64m -mx=9 "$module" webroot
  cp "$module" "$lite"
  7z x -so "$module" module.prop > module.prop
  sed -i 's/^name=NetProxy$/name=NetProxy Lite/;s|/update\.json$|/update-lite.json|' module.prop
  grep -q '^updateJson=.*/update-lite\.json$' module.prop
  printf 'lite=true\n' >> module.prop
  7z a -tzip -mx=0 "$lite" module.prop
  7z a -tzip -mx=0 "$module" NetProxy.apk
)
7z t "$module"
7z t "$lite"
