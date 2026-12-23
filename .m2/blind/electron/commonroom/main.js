const { app, BrowserWindow } = require('electron');
const path = require('node:path');

const base = (process.env.AF_BASE_URL || 'http://127.0.0.1:4320').replace(/\/+$/, '');
const variant = process.env.APP_VARIANT || '';

function open() {
  const win = new BrowserWindow({
    width: 1080,
    height: 760,
    minWidth: 620,
    minHeight: 420,
    title: 'Commonroom',
    webPreferences: {
      preload: path.join(__dirname, 'preload.js'),
      contextIsolation: true,
      nodeIntegration: false,
      additionalArguments: [`--room-base=${base}`, `--room-variant=${variant}`],
    },
  });
  win.webContents.setWindowOpenHandler(() => ({ action: 'deny' }));
  win.loadFile('index.html');
}

app.whenReady().then(() => {
  open();
  app.on('activate', () => {
    if (BrowserWindow.getAllWindows().length === 0) open();
  });
});

app.on('window-all-closed', () => {
  if (process.platform !== 'darwin') app.quit();
});
