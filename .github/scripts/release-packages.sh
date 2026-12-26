#!/usr/bin/env sh
# 功能: 按同一版本与构建号核对全部安装包，输出精确文件名并生成 Android 更新清单。
# 用法: release-packages.sh <完整版模块包> <发布标签>
set -eu
base=${1%_android_arm64.zip}
tag=$2
repo=${GITHUB_REPOSITORY:?}
test "$base" != "$1"
printf '%s\n' "$base" | grep -Eq '^NetProxy_v[0-9]+\.[0-9]+\.[0-9]+(-[a-zA-Z0-9.-]+)?_[1-9][0-9]*$'
version=${base%_*}
version=${version#NetProxy_}
if [ "$tag" = nightly ]; then
  changelog="https://github.com/$repo/releases/tag/nightly"
else
  test "$version" = "$tag"
  changelog="https://raw.githubusercontent.com/$repo/refs/heads/main/docs/changelog.md"
fi
for variant in '' _lite; do
  for target in android_arm64.zip windows_x64.msi linux_amd64.deb linux_amd64.rpm; do
    file="${base}_${target%.*}$variant.${target##*.}"
    test -s "$file" || { echo "缺少安装包: $file" >&2; exit 1; }
    printf '%s\n' "$file"
  done
done
case "$tag" in *-*) exit 0 ;; esac
for variant in '' _lite; do
  manifest=update.json
  if [ -n "$variant" ]; then manifest=update-lite.json; fi
  printf '{"version":"Module %s","versionCode":%s,"zipUrl":"https://github.com/%s/releases/download/%s/%s_android_arm64%s.zip","changelog":"%s"}\n' \
    "$version" "${base##*_}" "$repo" "$tag" "$base" "$variant" "$changelog" > "$manifest"
done
