#!/usr/bin/env bash
# 文件: src/packaging/linux/package.sh
# 功能: 构建桌面管理器、宿主和内核，生成不含用户数据的 DEB 和 RPM 安装包。
# 用法: bash src/packaging/linux/package.sh [输出目录] [已构建的面板目录] [all|prepare|package]
# 依赖: Linux x64、JDK 25、Go、Node.js、Git、dpkg-deb、rpmbuild
set -euo pipefail
cd "$(dirname "$0")/../../.."
test "$(uname -sm)" = 'Linux x86_64'
test "$(git rev-parse --is-shallow-repository)" = false
version=$(tr -d '\r\n' < VERSION)
build=$(git rev-list --count HEAD)
out=${1:-.agents/artifacts}
mkdir -p "$out"
base="$out/NetProxy_v${version}_${build}_linux_amd64"
for file in "$base"{,_lite}.{deb,rpm}; do
  test ! -e "$file" || { echo "文件已存在: $file" >&2; exit 1; }
done
phase=${3:-all}
case "$phase" in all|prepare|package) ;; *) echo "无效构建阶段: $phase" >&2; exit 1 ;; esac
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
stage="$work/root"
app="$stage/opt/netproxy"
host="$app/host"
pack=src/packaging/linux
desktop=src/manager/desktop/build/compose/binaries/main-release/app/NetProxy
if [[ $phase == package ]]; then
  tar -xf "$out/linux-image.tar" -C "$work"
  desktop="$work/NetProxy"
else
  mkdir -p "$app" "$host/bin" "$stage/DEBIAN"

  tasks=(:shared:desktopTest :desktop:createReleaseDistributable)
  if [[ $phase == all && -z ${2:-} ]]; then tasks+=(:web:wasmJsBrowserDistribution); fi
  (cd src/manager && sh gradlew "${tasks[@]}" --build-cache --console=plain)
  cp -a src/defaults "$host/"
  rm "$host/defaults/inbound/"{windows,android}.json
  find "$host/defaults" -type f -exec chmod 0644 {} +
  cp LICENSE NOTICE "$app/"

  export CGO_ENABLED=0 GOAMD64=v1
  export GOTOOLCHAIN="go$(awk '/^go / {print $2; exit}' src/netproxyd/go.mod)"
  telemetry=$(node .github/scripts/telemetry-flags.mjs)
  go -C src/netproxyd build -mod=readonly -trimpath -buildvcs=false -pgo=auto \
    -ldflags="-s -w -buildid= -X main.version=v$version -X main.build=$build $telemetry" -o "$host/bin/netproxyd" ./cmd/netproxyd
  core=$(node .github/scripts/build-core.mjs linux "$host/bin/sing-box")
  cp "$core/LICENSE" "$host/SING-BOX-LICENSE.txt"
  install -Dm644 "$pack/netproxyd.service" "$stage/usr/lib/systemd/system/netproxyd.service"
  install -m755 "$pack"/{postinst,prerm,postrm} "$stage/DEBIAN/"
  if [[ $phase == prepare ]]; then
    # 跨任务传递时保留启动器权限和运行时符号链接。
    tar -cf "$out/linux-image.tar" -C "$work" root -C "$PWD/${desktop%/*}" NetProxy
    exit 0
  fi
fi
sh .github/scripts/stage-web-panel.sh "${2:-src/manager/web/build/dist/wasmJs/productionExecutable}" "$host/webroot"
# 同一个包名和服务名，先封装后台，再追加原生管理器。
for variant in _lite ''; do
  lite=1
  deps='adduser, init-system-helpers, systemd, libc6'
  description='NetProxy Lite proxy service with Web panel'
  if [[ -z $variant ]]; then
    lite=0
    cp -a "$desktop/." "$app/"
    cp src/manager/android/src/main/assets/licenses/Scripta-LICENSE.txt "$app/"
    install -Dm644 "$pack/netproxy.desktop" "$stage/usr/share/applications/netproxy.desktop"
    deps+=', libstdc++6, libx11-6, libxext6, libxi6, libxrender1, libxtst6, libfontconfig1, libfreetype6, libgl1, libzstd1, zlib1g'
    description='NetProxy desktop manager and proxy service with Web panel'
  fi
  file="$base$variant.deb"
  rpm_file="$base$variant.rpm"
  # Debian 用 ~ 排序预发布版，使 alpha、beta 均早于同版本正式版。
  printf '%s\n' 'Package: netproxy' "Version: ${version/-/\~}-$build" 'Architecture: amd64' \
    'Maintainer: NetProxy <Fanju6@users.noreply.github.com>' \
    "Depends: $deps" "Description: $description" > "$stage/DEBIAN/control"
  # 两种格式只读同一个暂存目录，均结束后才能追加管理器或清理目录。
  (
    dpkg-deb --root-owner-group -Zxz -z9 --build "$stage" "$file"
    bash tests/linux_package_test.sh "$file"
  ) &
  deb_pid=$!
  (
    rpmbuild -bb --define "_topdir $work/rpmbuild$variant" --define "stage $stage" \
      --define "app_version ${version/-/\~}" --define "build_number $build" --define "lite $lite" "$pack/netproxy.spec"
    cp "$work/rpmbuild$variant"/RPMS/x86_64/*.rpm "$rpm_file"
    rpmkeys --checksig "$rpm_file"
    rpm -qpl "$rpm_file" > "$work/rpm-files"
    for entry in /opt/netproxy/host/{bin/{sing-box,netproxyd},webroot/index.html} /usr/lib/systemd/system/netproxyd.service; do
      grep -Fxq "$entry" "$work/rpm-files"
    done
    if [[ -z $variant ]]; then
      grep -Fxq /opt/netproxy/bin/NetProxy "$work/rpm-files"
    elif grep -Eq '^/opt/netproxy/(bin|lib)/|netproxy\.desktop$' "$work/rpm-files"; then
      exit 1
    fi
  ) &
  rpm_pid=$!
  status=0
  wait "$deb_pid" || status=$?
  wait "$rpm_pid" || status=$?
  if (( status != 0 )); then exit "$status"; fi
  sha256sum "$file" "$rpm_file"
done
