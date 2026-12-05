// ACTX Electron main process: frameless window, IPC bridge, and the
// `actx app-server` (JSON-RPC over stdio) child process manager.
'use strict';

const { app, BrowserWindow, ipcMain, Menu, dialog } = require('electron');
const { spawn } = require('child_process');
const path = require('path');
const { StringDecoder } = require('string_decoder');

// Repo root: <repo>/app/front -> up two levels in dev; resourcesPath when packaged.
const repoRoot = app.isPackaged ? process.resourcesPath : path.join(__dirname, '..', '..');
// Binary name follows the platform: actx.exe on Windows, actx elsewhere.
// 二进制名跟随平台：Windows 为 actx.exe，其余为 actx。
const exeName = process.platform === 'win32' ? 'actx.exe' : 'actx';
const binPath = process.env.ACTX_BIN || path.join(repoRoot, exeName);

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
    backgroundColor: '#05090b',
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
