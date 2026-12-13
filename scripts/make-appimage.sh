#!/usr/bin/env bash
# 在 Linux(Docker) 容器内把 linux-unpacked 打成 AppImage。
# Windows 无法运行 mksquashfs（Linux 程序），因此借 Docker 完成最后一步；
# 容器把仓库根挂载到 /work，产物直接写回 app/front/release/。
# 用法（Windows 宿主）: make front-appimage
set -euo pipefail

WORK=/work
VERSION=$(sed -n 's/.*"version": *"\([^"]*\)".*/\1/p' "$WORK/app/front/package.json" | head -1)
SRC="$WORK/app/front/release/linux-unpacked"
OUT="$WORK/app/front/release/ACTX-$VERSION.AppImage"
TOOL=/tmp/appimagetool-x86_64.AppImage

[ -d "$SRC" ] || { echo "missing $SRC (先 make front-linux)"; exit 1; }
[ -f "$WORK/app/front/build/icons/256.png" ] || { echo "missing icons/256.png"; exit 1; }

# ubuntu 基础镜像没有 curl / file（appimagetool 依赖 file 识别 ELF）
command -v curl >/dev/null 2>&1 && command -v file >/dev/null 2>&1 || {
  apt-get update -qq
  apt-get install -y -qq --no-install-recommends curl ca-certificates file
}

# appimagetool 打包工具（缓存在挂载的 release 目录，避免容器每次重下；
# 可 APPIMAGETOOL_URL=... 覆盖为镜像地址）
TOOL="$WORK/app/front/release/.appimagetool-x86_64.AppImage"
if [ ! -s "$TOOL" ]; then
  URL="${APPIMAGETOOL_URL:-https://github.com/AppImage/AppImageKit/releases/download/continuous/appimagetool-x86_64.AppImage}"
  curl -fL --retry 5 --retry-delay 2 -o "$TOOL" "$URL"
fi
chmod +x "$TOOL"

# 组装 AppDir：应用本体 + 图标 + desktop 入口 + AppRun 启动器
APPDIR=/tmp/ACTX.AppDir
rm -rf "$APPDIR"
mkdir -p "$APPDIR"
cp -r "$SRC"/. "$APPDIR"/

cp "$WORK/app/front/build/icons/256.png" "$APPDIR/actx-front.png"
ln -sf actx-front.png "$APPDIR/.DirIcon"
cat > "$APPDIR/actx-front.desktop" <<EOF
[Desktop Entry]
Name=ACTX
Comment=ACTX AI agent desktop client
Exec=actx-front
Terminal=false
Type=Application
Categories=Development;
Icon=actx-front
EOF

cat > "$APPDIR/AppRun" <<'EOF'
#!/bin/sh
here=$(dirname "$(readlink -f "$0")")
exec "$here/actx-front" "$@"
EOF
chmod +x "$APPDIR/AppRun"

"$TOOL" --appimage-extract-and-run "$APPDIR" "$OUT"
echo "done: $OUT"
