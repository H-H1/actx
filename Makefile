# ACTX CLI Makefile
# 主要目标: build / run / test / vet / fmt / front / clean

BINARY    := actx
PKG       := ./...
MAIN      := ./cmd/actx
FRONT_DIR := app/front

.PHONY: all build run test vet fmt tidy front front-installer front-zip front-linux front-linux-installer front-appimage front-all linux-prepare clean install help

all: fmt vet build

## build: 编译 ACTX 可执行文件 (默认生成 actx.exe)
build:
	go build -o $(BINARY).exe $(MAIN)

## run: 以交互模式运行 ACTX
run:
	go run $(MAIN)

## test: 运行全部单元测试
test:
	go test $(PKG)

## vet: 运行 go vet 静态检查
vet:
	go vet $(PKG)

## fmt: 格式化所有 Go 源码
fmt:
	gofmt -w $(shell find . -name '*.go' -not -path './vendor/*')

## tidy: 整理 go.mod / go.sum
tidy:
	go mod tidy

## front: 打包 Electron 前端（目录包），后端 actx.exe 一并打入 resources
front: build
	cd $(FRONT_DIR) && pnpm install && pnpm exec electron-builder --dir

## front-installer: 打包前端并生成安装程序（Windows 为 NSIS 安装包）
front-installer: build
	cd $(FRONT_DIR) && pnpm install && pnpm exec electron-builder

## front-zip: 生成免安装便携包 ACTX-portable.zip（解压即用）
front-zip: front
	powershell -NoProfile -Command "Compress-Archive -Path '$(FRONT_DIR)/release/win-unpacked/*' -DestinationPath '$(FRONT_DIR)/release/ACTX-portable.zip' -Force"

## front-linux: 交叉打包 Linux 前端目录包（linux-unpacked，后端 actx-linux 一并打入）
## 在 Windows 上交叉打包：需单独下载 Linux 版 Electron（npmmirror 镜像，不走 GitHub），
## 并用 -c.electronDist 覆盖 package.json 里指向 win 版的 electronDist。
ELECTRON_VERSION := $(shell node -p "require('./app/front/node_modules/electron/package.json').version")
ELECTRON_LINUX_ZIP := $(FRONT_DIR)/release/electron-v$(ELECTRON_VERSION)-linux-x64.zip
ELECTRON_LINUX_DIR := $(FRONT_DIR)/release/electron-dist-linux

## linux-prepare: front-linux* 的公共前置——交叉编译后端 + 准备 Linux 版 Electron
linux-prepare:
	GOOS=linux GOARCH=amd64 go build -o actx-linux $(MAIN)
	mkdir -p $(FRONT_DIR)/release
	@test -f $(ELECTRON_LINUX_ZIP) || curl -fL --retry 3 -o $(ELECTRON_LINUX_ZIP) https://npmmirror.com/mirrors/electron/v$(ELECTRON_VERSION)/electron-v$(ELECTRON_VERSION)-linux-x64.zip
	rm -rf $(ELECTRON_LINUX_DIR)
	mkdir -p $(ELECTRON_LINUX_DIR)
	@# Git Bash 下 GNU tar 1.35 不支持 zip，改用 unzip / bsdtar / PowerShell 解压
	@if command -v unzip >/dev/null 2>&1; then \
		unzip -q -o $(ELECTRON_LINUX_ZIP) -d $(ELECTRON_LINUX_DIR); \
	elif command -v bsdtar >/dev/null 2>&1; then \
		bsdtar -xf $(ELECTRON_LINUX_ZIP) -C $(ELECTRON_LINUX_DIR); \
	else \
		powershell -NoProfile -Command "Expand-Archive -Path '$(ELECTRON_LINUX_ZIP)' -DestinationPath '$(ELECTRON_LINUX_DIR)' -Force"; \
	fi

front-linux: linux-prepare
	cd $(FRONT_DIR) && pnpm install && pnpm exec electron-builder --linux --dir -c.electronDist=release/electron-dist-linux
	@echo "done: $(FRONT_DIR)/release/linux-unpacked (chmod +x actx-front resources/actx on Linux)"

## front-linux-installer: 打包 Linux .deb 安装包（scripts/make-deb.js 纯 Node 实现，Windows 可交叉打包）
## 注：electron-builder 的 deb/rpm/AppImage 都依赖 fpm/mksquashfs 等 Linux 工具，Windows 上无法构建；
## 在 Linux 机器上直接跑 pnpm exec electron-builder --linux 可额外生成 AppImage。
front-linux-installer: front-linux
	node scripts/make-deb.js
	@echo "install on Debian/Ubuntu: sudo dpkg -i app/front/release/actx-front_0.1.0_amd64.deb"

## front-appimage: 借 Docker(Ubuntu) 把 linux-unpacked 打成 AppImage（mksquashfs 是 Linux 程序，
## Windows 无法构建；需先启动 Docker Desktop，产物写回 release 目录）
front-appimage: front-linux
	docker run --rm -v "$(CURDIR):/work" -w /work ubuntu:24.04 bash scripts/make-appimage.sh

## front-all: 一次打包全平台产物（Windows 安装包 + 便携 zip + Linux 目录包 + deb + AppImage）
front-all: front-installer front-zip front-linux-installer front-appimage
	@echo "all artifacts in $(FRONT_DIR)/release:"

## clean: 删除编译产物
clean:
	rm -f $(BINARY).exe
	rm -rf $(FRONT_DIR)/dist $(FRONT_DIR)/release

## install: 安装到 GOPATH/bin
install:
	go install $(MAIN)

## help: 显示所有目标
help:
	@echo "可用目标:"
	@grep -E '^## ' Makefile | sed 's/## //'
