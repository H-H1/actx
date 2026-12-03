// ACTX Electron preload: the only bridge between renderer and main.
// contextIsolation: true, nodeIntegration: false — renderer never touches node.
'use strict';

const { contextBridge, ipcRenderer } = require('electron');

contextBridge.exposeInMainWorld('actx', {
  // App metadata (repo root used as conversation cwd, binary path, platform).
  getInfo: () => ipcRenderer.invoke('app:info'),

  // Native directory picker; resolves to a path string or null on cancel.
  // 系统目录选择框；取消时返回 null。
  pickDirectory: () => ipcRenderer.invoke('dialog:pick-directory'),

  rpc: {
    // request(method, params) -> Promise resolved with JSON-RPC result.
    request: (method, params) => ipcRenderer.invoke('rpc:request', method, params || {}),
    // One-way notification to the server (e.g. "initialized").
    notify: (method, params) => ipcRenderer.send('rpc:notify', method, params || {}),
    // Reply to a server-initiated request (approval verdict): {"id":N,"result":{"decision":...}}.
    respond: (id, result) => ipcRenderer.send('rpc:respond', id, result),
    // Subscribe to every server-initiated message (notifications + approval
    // requests, which carry an id). Returns an unsubscribe function.
    onNotification: (cb) => {
      const handler = (_event, msg) => cb(msg);
      ipcRenderer.on('rpc:notification', handler);
      return () => ipcRenderer.removeListener('rpc:notification', handler);
    },
    // Child process exited / failed to spawn.
    onExit: (cb) => {
      const handler = (_event, info) => cb(info);
      ipcRenderer.on('rpc:exit', handler);
      return () => ipcRenderer.removeListener('rpc:exit', handler);
    },
  },

  window: {
    minimize: () => ipcRenderer.send('window:minimize'),
    maximize: () => ipcRenderer.send('window:maximize'), // toggles max/restore
    close: () => ipcRenderer.send('window:close'),
    // Open an http(s) link with the system browser (main validates the URL).
    // 用系统浏览器打开 http(s) 链接（主进程校验 URL）。
    openExternal: (url) => ipcRenderer.send('window:open-external', url),
    onMaximized: (cb) => {
      const handler = (_event, value) => cb(value);
      ipcRenderer.on('window:maximized', handler);
      return () => ipcRenderer.removeListener('window:maximized', handler);
    },
  },
});
