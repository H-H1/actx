// ACTX Electron main process: frameless window, IPC bridge, and the
// `actx app-server` (JSON-RPC over stdio) child process manager.
'use strict';

const { app, BrowserWindow, ipcMain, Menu, dialog } = require('electron');
const { spawn } = require('child_process');
const fs = require('fs');
const os = require('os');
const path = require('path');
const { StringDecoder } = require('string_decoder');

// Keep Electron's userData (cache, Local Storage, GPU cache, ...) inside
// ~/.ACTX/front instead of %APPDATA%\actx-front so all ACTX data lives in
// one place. Must run before app "ready". Migrates the legacy directory
// once when possible; if it is locked or on another volume, start fresh.
// 将 Electron 的 userData（缓存、Local Storage、GPU 缓存等）收敛到
// ~/.ACTX/front，而不是 %APPDATA%\actx-front，让 ACTX 数据集中一处。
// 必须在 app "ready" 之前执行。旧目录尽可能一次性搬移；被占用或跨卷时
// 直接使用全新目录。
const legacyUserData = app.getPath('userData');
const newUserData = path.join(os.homedir(), '.ACTX', 'front');
try {
  if (!fs.existsSync(newUserData)) {
    fs.mkdirSync(path.dirname(newUserData), { recursive: true });
    if (fs.existsSync(legacyUserData)) fs.renameSync(legacyUserData, newUserData);
  }
} catch {
  // Migration is best-effort only. 迁移失败不影响启动。
}
app.setPath('userData', newUserData);

// Repo root: <repo>/app/front -> up two levels in dev; resourcesPath when packaged.
const repoRoot = app.isPackaged ? process.resourcesPath : path.join(__dirname, '..', '..');
// Binary name follows the platform: actx.exe on Windows, actx elsewhere.
// 二进制名跟随平台：Windows 为 actx.exe，其余为 actx。
const exeName = process.platform === 'win32' ? 'actx.exe' : 'actx';
const binPath = process.env.ACTX_BIN || path.join(repoRoot, exeName);

// Install bundled skills (repo skills/, packaged to <resources>/skills) into
// ~/.ACTX/skills. Only missing skill dirs are copied — user-modified or
// previously installed versions are left untouched.
// 安装内置技能（仓库 skills/，打包后位于 resources/skills）到 ~/.ACTX/skills。
// 只复制尚不存在的技能目录，用户已修改或已安装的版本不会被覆盖。
function installBundledSkills() {
  const srcDir = path.join(repoRoot, 'skills');
  const destRoot = path.join(os.homedir(), '.ACTX', 'skills');
  try {
    if (!fs.existsSync(srcDir)) return;
    let n = 0;
    for (const name of fs.readdirSync(srcDir)) {
      const src = path.join(srcDir, name);
      const dest = path.join(destRoot, name);
      if (!fs.statSync(src).isDirectory()) continue;
      // A valid skill dir carries a SKILL.md (case-insensitive); skip junk.
      // 有效的技能目录必须带 SKILL.md（大小写不敏感），跳过无关目录。
      const hasSkillMd = fs.readdirSync(src).some((f) => /^skill\.md$/i.test(f));
      if (!hasSkillMd) continue;
      if (fs.existsSync(dest)) continue;
      fs.mkdirSync(destRoot, { recursive: true });
      fs.cpSync(src, dest, { recursive: true });
      n++;
    }
    if (n) console.log('[actx-front] installed skills:', n);
  } catch (err) {
    console.log('[actx-front] skills install skipped:', err.message);
  }
}
installBundledSkills();

let win = null;
let child = null;
let nextRequestId = 1;
const pendingRequests = new Map(); // JSON-RPC id -> { resolve, reject }

/* ---------------- app-server child bridge ---------------- */

function writeMessage(obj) {
  if (!child || !child.stdin || !child.stdin.writable) return false;
  child.stdin.write(JSON.stringify(obj) + '\n');
  return true;
}

// Classify one JSONL message: response to our request vs notification /
// server-initiated request (approval). Outbound lines carry no jsonrpc header.
function handleServerLine(line) {
  let msg;
  try {
    msg = JSON.parse(line);
  } catch (err) {
    return;
  }
  if (msg && msg.id !== undefined && (msg.result !== undefined || msg.error !== undefined)) {
    const pending = pendingRequests.get(msg.id);
    if (pending) {
      pendingRequests.delete(msg.id);
      if (msg.error) pending.reject(new Error('[' + msg.error.code + '] ' + msg.error.message));
      else pending.resolve(msg.result === undefined ? null : msg.result);
    }
    return;
  }
  if (msg && msg.method) {
    forwardToRenderer({ id: msg.id, method: msg.method, params: msg.params || {} });
  }
}

function forwardToRenderer(msg) {
  if (win && !win.isDestroyed()) win.webContents.send('rpc:notification', msg);
}

function spawnAppServer() {
  console.log('[actx-front] spawning:', binPath, 'app-server');
  child = spawn(binPath, ['app-server'], { cwd: repoRoot, stdio: ['pipe', 'pipe', 'pipe'] });

  let buffer = '';
  const decoder = new StringDecoder('utf8');
  child.stdout.on('data', (chunk) => {
    buffer += decoder.write(chunk);
    let idx;
    while ((idx = buffer.indexOf('\n')) >= 0) {
      const line = buffer.slice(0, idx).trim();
      buffer = buffer.slice(idx + 1);
      if (line) handleServerLine(line);
    }
  });
  child.stdout.on('end', () => {
    buffer += decoder.end();
    if (buffer.trim()) handleServerLine(buffer.trim());
  });

  // stderr is passed through to the console for debugging.
  child.stderr.on('data', (chunk) => {
    console.log('[actx-app-server]', String(chunk).trim());
  });

  child.on('exit', (code) => notifyDisconnected(code, null));
  child.on('error', (err) => notifyDisconnected(-1, err.message));
}

function notifyDisconnected(code, message) {
  for (const pending of pendingRequests.values()) {
    pending.reject(new Error(message ? 'app-server: ' + message : 'app-server exited (' + code + ')'));
  }
  pendingRequests.clear();
  if (win && !win.isDestroyed()) win.webContents.send('rpc:exit', { code, message });
}

/* ---------------- IPC from renderer ---------------- */

ipcMain.handle('rpc:request', (_event, method, params) => {
  return new Promise((resolve, reject) => {
    if (!writeMessage({ id: nextRequestId, method, params: params || {} })) {
      reject(new Error('app-server 未运行（请先 go build -o ' + exeName + ' ./cmd/actx 并重启应用）'));
      return;
    }
    pendingRequests.set(nextRequestId, { resolve, reject });
    nextRequestId += 1;
  });
});

ipcMain.on('rpc:notify', (_event, method, params) => {
  writeMessage({ method, params: params || {} });
});

// Renderer's verdict for a server-initiated approval request: {"id":N,"result":{...}}.
ipcMain.on('rpc:respond', (_event, id, result) => {
  writeMessage({ id, result: result || {} });
});

ipcMain.handle('app:info', () => ({ repoRoot, binPath, platform: process.platform }));

/* ---------------- message archive (JSONL per conversation) ---------------- */
// Each conversation's rendered message archive lives in its own JSONL file
// under ~/.ACTX/front/messages/<id>.jsonl. Every line is a full snapshot
// {ts, html}. Append-only; reading takes the last valid line. Keeps large
// message data out of localStorage and survives crashes to the last write.
// 每个会话的渲染消息存档存放在 ~/.ACTX/front/messages/<id>.jsonl，每行是
// 一次完整快照 {ts, html}，追加写；恢复时取最后一条有效行。把大数据移出
// localStorage，崩溃最多丢最后一次写入。
const messagesDir = path.join(os.homedir(), '.ACTX', 'front', 'messages');
const MSG_COMPACT_BYTES = 512 * 1024;

function msgFilePath(id) {
  if (typeof id !== 'string' || !/^[A-Za-z0-9_-]+$/.test(id)) {
    throw new Error('invalid conversation id');
  }
  return path.join(messagesDir, id + '.jsonl');
}

ipcMain.handle('msg:read', (_event, id) => {
  let file;
  try {
    file = msgFilePath(id);
  } catch {
    return null;
  }
  let raw;
  try {
    raw = fs.readFileSync(file, 'utf8');
  } catch {
    return null;
  }
  const lines = raw.split('\n');
  for (let i = lines.length - 1; i >= 0; i--) {
    const line = lines[i].trim();
    if (!line) continue;
    try {
      const rec = JSON.parse(line);
      if (rec && typeof rec.html === 'string') {
        return { html: rec.html, tokens: rec.tokens || null };
      }
    } catch {
      // skip a torn/corrupt line and keep looking backwards
    }
  }
  return null;
});

ipcMain.handle('msg:append', (_event, id, html, tokens) => {
  if (typeof html !== 'string') return;
  const file = msgFilePath(id);
  fs.mkdirSync(messagesDir, { recursive: true });
  const rec = { ts: Date.now(), html };
  // 快照同时带上该会话的 token 用量，使圆环数据与消息存档一起落盘，
  // 即使 localStorage 尚未刷盘也能按存档恢复。
  if (tokens && typeof tokens === 'object') {
    rec.tokens = { input: tokens.input || 0, output: tokens.output || 0 };
  }
  const line = JSON.stringify(rec) + '\n';
  fs.appendFileSync(file, line, 'utf8');
  // Each line is a complete snapshot, so when the file grows past the
  // threshold the latest line alone is sufficient: rewrite atomically via
  // a temp file + rename. A leading compact pointer line is kept so the
  // new conversation stays traceable back to its predecessor.
  // 每行都是完整快照，文件超过阈值后只保留最新一行即可：临时文件 + 重命名
  // 原子替换。文件首行的压缩指针行会保留，使新会话仍可追溯回旧会话。
  try {
    if (fs.statSync(file).size > MSG_COMPACT_BYTES) {
      let head = '';
      try {
        const raw = fs.readFileSync(file, 'utf8');
        const first = raw.split('\n')[0].trim();
        if (first) {
          const rec0 = JSON.parse(first);
          if (rec0 && rec0.type === 'compact') head = first + '\n';
        }
      } catch {
        // ignore malformed head
      }
      const tmp = file + '.tmp';
      fs.writeFileSync(tmp, head + line, 'utf8');
      fs.renameSync(tmp, file);
    }
  } catch {
    // compaction is best-effort
  }
});

// Fork a conversation's message archive during context compaction: the new
// file starts with a pointer line back to the old conversation, followed by
// the full rendered snapshot (old history + compact notice); the old file
// gets a final snapshot plus a superseded pointer forward to the new one.
// 压缩时派生会话消息存档：新文件首行是指回旧会话的指针，随后是完整渲染
// 快照（旧历史 + 压缩提示）；旧文件追加最后一次快照和指向新会话的
// superseded 指针。两边指针同时记录前端 JSONL 与后端 rollout 的 id 与路径。
ipcMain.handle('msg:fork', (_event, oldId, newId, oldHtml, newHtml, oldTokens, newTokens) => {
  const oldFile = msgFilePath(oldId);
  const newFile = msgFilePath(newId);
  if (oldFile === newFile) return;
  fs.mkdirSync(messagesDir, { recursive: true });
  const now = Date.now();
  const rolloutDir = path.join(os.homedir(), '.ACTX', 'rollouts');
  const tok = (t) => (t && typeof t === 'object'
    ? { input: t.input || 0, output: t.output || 0 }
    : undefined);
  if (typeof oldHtml === 'string') {
    const snap = { ts: now, html: oldHtml };
    if (tok(oldTokens)) snap.tokens = tok(oldTokens);
    const next = {
      type: 'superseded',
      ts: now,
      next: {
        id: newId,
        messages: newFile,
        rollout: path.join(rolloutDir, newId + '.json'),
      },
    };
    fs.appendFileSync(oldFile, JSON.stringify(snap) + '\n' + JSON.stringify(next) + '\n', 'utf8');
  }
  if (typeof newHtml === 'string') {
    const prev = {
      type: 'compact',
      ts: now,
      prev: {
        id: oldId,
        messages: oldFile,
        rollout: path.join(rolloutDir, oldId + '.json'),
      },
    };
    const snap = { ts: now, html: newHtml };
    if (tok(newTokens)) snap.tokens = tok(newTokens);
    const tmp = newFile + '.tmp';
    fs.writeFileSync(tmp, JSON.stringify(prev) + '\n' + JSON.stringify(snap) + '\n', 'utf8');
    fs.renameSync(tmp, newFile);
  }
});

ipcMain.handle('msg:delete', (_event, id) => {
  let file;
  try {
    file = msgFilePath(id);
  } catch {
    return;
  }
  try {
    fs.unlinkSync(file);
  } catch (err) {
    if (err && err.code !== 'ENOENT') throw err;
  }
});

// Native directory picker for workspace creation. Returns the picked path or
// null when cancelled. 新建工作区时选择目录；取消返回 null。
ipcMain.handle('dialog:pick-directory', async () => {
  if (!win) return null;
  const result = await dialog.showOpenDialog(win, {
    title: '选择工作区目录',
    properties: ['openDirectory', 'createDirectory'],
  });
  if (result.canceled || !result.filePaths.length) return null;
  return result.filePaths[0];
});

ipcMain.on('window:minimize', () => {
  if (win) win.minimize();
});
ipcMain.on('window:maximize', () => {
  if (!win) return;
  if (win.isMaximized()) win.unmaximize();
  else win.maximize();
});
ipcMain.on('window:close', () => {
  if (win) win.close();
});
// Open http(s) links with the system browser; everything else is rejected.
// 用系统浏览器打开 http(s) 链接；其他协议一律拒绝。
ipcMain.on('window:open-external', (_event, url) => {
  if (typeof url === 'string' && /^https?:\/\//.test(url)) {
    const { shell } = require('electron');
    shell.openExternal(url);
  }
});

/* ---------------- window ---------------- */

function createWindow() {
  win = new BrowserWindow({
    width: 1280,
    height: 820,
    minWidth: 960,
    minHeight: 640,
    frame: false,
    // Neutral background; the page paints its own theme via prefers-color-scheme.
    // 中性底色，页面用 prefers-color-scheme 自行绘制主题。
    backgroundColor: '#09090b',
    // 开发模式下 electron.exe 是默认图标，须显式指定窗口图标；
    // 打包后 exe 自带图标，此配置不影响。
    icon: path.join(__dirname, 'build', 'icon.ico'),
    webPreferences: {
      preload: path.join(__dirname, 'preload.js'),
      contextIsolation: true,
      nodeIntegration: false,
    },
  });

  win.loadFile(path.join(__dirname, 'renderer', 'index.html'));

  const sendMaxState = () => {
    if (!win.isDestroyed()) win.webContents.send('window:maximized', win.isMaximized());
  };
  win.on('maximize', sendMaxState);
  win.on('unmaximize', sendMaxState);
  win.webContents.once('did-finish-load', sendMaxState);
  win.on('closed', () => {
    win = null;
  });
}

app.whenReady().then(() => {
  Menu.setApplicationMenu(null); // UI menus are rendered in the custom titlebar.
  spawnAppServer();
  createWindow();
});

app.on('window-all-closed', () => {
  app.quit();
});

app.on('before-quit', () => {
  if (child) {
    try {
      child.stdin.end();
      child.kill();
    } catch (err) {
      // ignore teardown errors
    }
  }
});
