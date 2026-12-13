'use strict';
// 将 app/front/release/linux-unpacked 打成 Debian .deb 安装包。
// 纯 Node 实现（ar + ustar tar + gzip），不依赖 fpm —— Windows 上也能交叉打包。
// 产物: app/front/release/actx-front_<version>_amd64.deb
//   程序装到 /opt/ACTX，桌面入口 /usr/share/applications/actx-front.desktop，
//   图标装到 /usr/share/icons/hicolor/，postinst 里给 chrome-sandbox 设 setuid。
// 权限说明: Windows 文件系统没有可执行位，这里在写 tar 时显式指定
//   0755（可执行/目录）/ 0644（普通文件），解决跨平台打包丢权限的问题。
const fs = require('fs');
const path = require('path');
const zlib = require('zlib');

const FRONT = path.resolve(__dirname, '..', 'app', 'front');
const SRC = path.join(FRONT, 'release', 'linux-unpacked');
const OUT = path.join(FRONT, 'release');
const pkg = JSON.parse(fs.readFileSync(path.join(FRONT, 'package.json'), 'utf8'));
const NAME = pkg.name;                     // actx-front
const VERSION = pkg.version;
const INSTALL_DIR = '/opt/ACTX';           // deb 数据树内的安装目录
const NOW = Math.floor(Date.now() / 1000);

// 需要可执行位的文件（相对 linux-unpacked）
const EXECUTABLES = new Set(['actx-front', 'chrome-sandbox', 'chrome_crashpad_handler', 'resources/actx']);

function maintainerOf(author) {
  if (author && typeof author === 'object') return `${author.name} <${author.email}>`;
  return String(author || 'unknown <unknown@example.com>');
}

/* ---------------- ustar tar ---------------- */

function writeOctal(buf, off, len, value) {
  buf.write(value.toString(8).padStart(len - 1, '0'), off, len - 1, 'ascii');
  buf.write('\0', off + len - 1, 1, 'ascii');
}

function tarEntry(name, type, mode, data) {
  if (Buffer.byteLength(name, 'utf8') > 100) throw new Error('tar name too long: ' + name);
  const buf = Buffer.alloc(512);
  buf.write(name, 0, 'utf8');
  writeOctal(buf, 100, 8, mode);
  writeOctal(buf, 108, 8, 0);            // uid
  writeOctal(buf, 116, 8, 0);            // gid
  writeOctal(buf, 124, 12, data ? data.length : 0);
  writeOctal(buf, 136, 12, NOW);         // mtime
  buf.write('        ', 148, 8, 'ascii'); // checksum 占位（空格）
  buf.write(type, 156, 1, 'ascii');
  buf.write('ustar\0', 257, 6, 'ascii');
  buf.write('00', 263, 2, 'ascii');
  buf.write('root', 265, 32, 'ascii');
  buf.write('root', 297, 32, 'ascii');
  let sum = 0;
  for (const b of buf) sum += b;
  buf.write(sum.toString(8).padStart(6, '0') + '\0 ', 148, 8, 'ascii');
  return buf;
}

function buildTar(entries) {
  const chunks = [];
  for (const e of entries) {
    chunks.push(tarEntry(e.name, e.type, e.mode, e.data));
    if (e.data) {
      chunks.push(e.data);
      const pad = (512 - (e.data.length % 512)) % 512;
      if (pad) chunks.push(Buffer.alloc(pad));
    }
  }
  chunks.push(Buffer.alloc(1024)); // 结束块
  return Buffer.concat(chunks);
}

/* ---------------- 收集数据树 ---------------- */

const entries = [];
function addDir(name) {
  entries.push({ name: name.endsWith('/') ? name : name + '/', type: '5', mode: 0o755 });
}
function addFile(name, data) {
  const rel = name.replace(/^opt\/ACTX\//, '');
  const mode = EXECUTABLES.has(rel) || /\.so(\.|$)/.test(path.basename(name)) ? 0o755 : 0o644;
  entries.push({ name, type: '0', mode, data });
}

function walk(dir, rel) {
  for (const item of fs.readdirSync(dir, { withFileTypes: true })) {
    const relPath = rel ? rel + '/' + item.name : item.name;
    const full = path.join(dir, item.name);
    if (item.isDirectory()) {
      addDir('opt/ACTX/' + relPath);
      walk(full, relPath);
    } else {
      addFile('opt/ACTX/' + relPath, fs.readFileSync(full));
    }
  }
}

if (!fs.existsSync(SRC)) throw new Error('not found: ' + SRC + ' (先跑 make front-linux)');
addDir('opt');
addDir('opt/ACTX');
walk(SRC, '');

// .desktop 桌面入口
addDir('usr');
addDir('usr/share');
addDir('usr/share/applications');
addFile('usr/share/applications/actx-front.desktop', Buffer.from(
  `[Desktop Entry]\n` +
  `Name=ACTX\n` +
  `Comment=ACTX AI agent desktop client\n` +
  `Exec=${INSTALL_DIR}/actx-front\n` +
  `Terminal=false\n` +
  `Type=Application\n` +
  `Categories=Development;\n` +
  `Icon=actx-front\n`, 'utf8'));

// 项目图标（app/front/build/icons/<size>.png）
addDir('usr/share/icons');
const iconSrc = path.join(FRONT, 'build', 'icons');
for (const size of ['16x16', '32x32', '48x48', '64x64', '128x128', '256x256']) {
  const file = path.join(iconSrc, `${size.replace('x', '')}.png`); // 16x16 -> 16.png
  if (!fs.existsSync(file)) continue;
  addDir(`usr/share/icons/hicolor`);
  addDir(`usr/share/icons/hicolor/${size}`);
  addDir(`usr/share/icons/hicolor/${size}/apps`);
  addFile(`usr/share/icons/hicolor/${size}/apps/actx-front.png`, fs.readFileSync(file));
}

let installedSize = 0;
for (const e of entries) if (e.data) installedSize += e.data.length;

/* ---------------- control.tar.gz ---------------- */

const control =
  `Package: ${NAME}\n` +
  `Version: ${VERSION}\n` +
  `Section: devel\n` +
  `Priority: optional\n` +
  `Architecture: amd64\n` +
  `Maintainer: ${maintainerOf(pkg.author)}\n` +
  `Depends: libgtk-3-0, libnotify4, libnss3, libxss1, libxtst6, xdg-utils, libatspi2.0-0, libuuid1, libsecret-1-0\n` +
  `Homepage: ${pkg.homepage || 'https://example.com'}\n` +
  `Installed-Size: ${Math.ceil(installedSize / 1024)}\n` +
  `Description: ${pkg.description}\n`;

const postinst =
  `#!/bin/sh\n` +
  `set -e\n` +
  `chmod 4755 ${INSTALL_DIR}/chrome-sandbox 2>/dev/null || true\n` +
  `exit 0\n`;

const controlTar = buildTar([
  { name: 'control', type: '0', mode: 0o644, data: Buffer.from(control, 'utf8') },
  { name: 'postinst', type: '0', mode: 0o755, data: Buffer.from(postinst, 'utf8') },
]);

/* ---------------- ar 归档 ---------------- */

function arMember(name, data) {
  const header = Buffer.alloc(60, 0x20); // dpkg 要求空格填充，不能是 NUL
  header.write(name.padEnd(16), 0, 'ascii'); // 成员名不加 '/'，直接空格填充
  header.write(String(NOW).padEnd(12), 16, 'ascii');   // mtime
  header.write('0'.padEnd(6), 28, 'ascii');            // uid
  header.write('0'.padEnd(6), 34, 'ascii');            // gid
  header.write('100644'.padEnd(8), 40, 'ascii');       // mode
  header.write(String(data.length).padEnd(10), 48, 'ascii'); // size
  header.write('`\n', 58, 'ascii');                    // magic
  const pad = data.length % 2 ? Buffer.alloc(1) : Buffer.alloc(0);
  return Buffer.concat([header, data, pad]);
}

const deb = Buffer.concat([
  Buffer.from('!<arch>\n', 'ascii'),
  arMember('debian-binary', Buffer.from('2.0\n', 'ascii')),
  arMember('control.tar.gz', zlib.gzipSync(controlTar)),
  arMember('data.tar.gz', zlib.gzipSync(buildTar(entries))),
]);

const outFile = path.join(OUT, `${NAME}_${VERSION}_amd64.deb`);
fs.writeFileSync(outFile, deb);
console.log(`done: ${outFile} (${(deb.length / 1024 / 1024).toFixed(1)} MB, ${entries.length} entries)`);
