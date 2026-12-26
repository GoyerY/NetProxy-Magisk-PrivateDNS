#!/usr/bin/env sh
# 文件: .github/scripts/publish-nightly.sh
# 功能: 发布已验证的 Android、Windows 与 Linux 开发包，保留同一个 nightly Release
# 用法: publish-nightly.sh <模块包文件名> <发布说明>
# 依赖: GitHub CLI、GITHUB_REPOSITORY、GITHUB_SHA、GH_TOKEN

set -eu

module="$1"
notes="$2"
test -s "$notes"

repo="${GITHUB_REPOSITORY:?}"
commit="${GITHUB_SHA:?}"
tag=nightly
title="NetProxy 测试版"

packages=$(sh "$(dirname "$0")/release-packages.sh" "$module" "$tag")
# 文件名已严格校验，不含空白或通配符。
set -- $packages

if assets=$(gh api "repos/$repo/releases/tags/$tag" --jq '
  if .immutable or .draft or (.prerelease | not) then error("不是可更新的 nightly 预发布")
  else .assets[] | select(.state == "uploaded") | .name end' 2>&1); then
  # nightly 标签只用作固定下载入口，不随构建推送；实际源码由发布说明标明。
  # 模块文件名按版本和提交计数生成，但同一次提交重试时可能与旧附件同名；必须覆盖，不能只更新说明。
  gh release upload "$tag" "$@" --clobber --repo "$repo"
  gh release upload "$tag" update.json update-lite.json --clobber --repo "$repo"
  gh release edit "$tag" --title "$title" --notes-file "$notes" --repo "$repo"

  # 保留其他资产，只移除由构建流程生成的旧模块 ZIP 与桌面安装包。
  while IFS= read -r asset; do
    if ! printf '%s\n' "$packages" | grep -Fxq -- "$asset" && printf '%s\n' "$asset" | grep -Eq '^NetProxy_v[0-9]+\.[0-9]+\.[0-9]+(-[a-zA-Z0-9.-]+)?_[0-9]+((_android_arm64(_lite)?)?\.zip|_windows_x64(_lite)?\.msi|_linux_amd64(_lite)?\.(deb|rpm))$'; then
      gh release delete-asset "$tag" "$asset" --yes --repo "$repo"
    fi
  done <<EOF
$assets
EOF
elif printf '%s\n' "$assets" | grep -Eq '^gh: .*\(HTTP 404\)$'; then
  gh release create "$tag" --target "$commit" --prerelease --latest=false --title "$title" --notes-file "$notes" --repo "$repo" "$@" update.json update-lite.json
else
  printf '%s\n' "$assets" >&2
  exit 1
fi
