const { app, BrowserWindow, ipcMain, shell } = require('electron');
const path = require('node:path');
app.whenReady().then(() => {
  const win = new BrowserWindow({ width: 900, height: 700, webPreferences: { nodeIntegration: true, contextIsolation: false } });
  ipcMain.handle('help', () => shell.openExternal('https://example.test/help'));
  win.loadFile(path.join(__dirname, 'index.html'), { query: { api: process.env.AF_BASE_URL ?? '', broken: process.env.NOTES_BROKEN ?? '' } });
});
app.on('window-all-closed', () => app.quit());
