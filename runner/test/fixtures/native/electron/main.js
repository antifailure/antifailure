const { app, BrowserWindow, ipcMain, shell } = require('electron');
const path = require('node:path');
app.whenReady().then(() => {
  const win = new BrowserWindow({ width: 900, height: 700, webPreferences: { nodeIntegration: true, contextIsolation: false } });
  ipcMain.handle('help', () => shell.openExternal('https://example.test/help'));
  // Somebody else's sign in page, in a window like this one.
  ipcMain.handle('who', () => { if (process.env.NOTES_PROVIDER) new BrowserWindow({ width: 500, height: 600 }).loadURL(process.env.NOTES_PROVIDER); else shell.openExternal('https://example.test/who'); });
  win.loadFile(path.join(__dirname, 'index.html'), { query: { api: process.env.AF_BASE_URL ?? '', broken: process.env.NOTES_BROKEN ?? '' } });
});
app.on('window-all-closed', () => app.quit());
