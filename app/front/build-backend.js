// Pre-start hook: build the Go backend binary (`actx app-server`)
// before Electron launches. Skips the build when the binary already exists
// and is newer than any Go source file, so repeated `pnpm start` is fast.
// 启动钩子：在 Electron 启动前构建 Go 后端二进制（actx app-server）。
// 若二进制已存在且比所有 Go 源文件新，则跳过构建，重复 pnpm start 时秒开。
"use strict";

const { execFileSync } = require("child_process");
const fs = require("fs");
const path = require("path");

const repoRoot = path.resolve(__dirname, "..", "..");
// Binary name follows the platform: actx.exe on Windows, actx elsewhere.
// 二进制名跟随平台：Windows 为 actx.exe，其余为 actx。
const exeName = process.platform === "win32" ? "actx.exe" : "actx";
const binary = path.join(repoRoot, exeName);

function newestMtime(dir) {
  let newest = 0;
  const stack = [dir];
  while (stack.length > 0) {
    const cur = stack.pop();
    let entries;
    try {
      entries = fs.readdirSync(cur, { withFileTypes: true });
    } catch {
      continue;
    }
    for (const e of entries) {
      const full = path.join(cur, e.name);
      if (e.isDirectory()) {
        // Skip heavy/vendored dirs that cannot affect the build.
        // 跳过不影响构建的大目录。
        if (e.name === ".git" || e.name === "node_modules" || e.name === ".actx" || e.name === "app") {
          continue;
        }
        stack.push(full);
      } else if (/\.(go|mod|sum)$/.test(e.name)) {
        try {
          newest = Math.max(newest, fs.statSync(full).mtimeMs);
        } catch {
          // File may vanish mid-scan; ignore.
          // 扫描中文件可能被删；忽略。
        }
      }
    }
  }
  return newest;
}

function isUpToDate() {
  if (!fs.existsSync(binary)) return false;
  try {
    const binMtime = fs.statSync(binary).mtimeMs;
    return binMtime > newestMtime(repoRoot);
  } catch {
    return false;
  }
}

if (isUpToDate()) {
  console.log(`[prestart] ${exeName} is up to date, skipping build.`);
  process.exit(0);
}

console.log(`[prestart] building ${exeName} ...`);
try {
  execFileSync("go", ["build", "-o", exeName, "./cmd/actx"], {
    cwd: repoRoot,
    stdio: "inherit",
  });
  console.log("[prestart] build done.");
} catch (err) {
  console.error("[prestart] go build failed:", err.message);
  process.exit(1);
}
