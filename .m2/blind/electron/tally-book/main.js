const { app, BrowserWindow, ipcMain, clipboard } = require('electron');
const fs = require('node:fs/promises');
const path = require('node:path');

const variant = process.env.APP_VARIANT || '';
const place = () => path.join(app.getPath('userData'), 'tally.json');

ipcMain.handle('book:load', async () => {
  try {
    return JSON.parse(await fs.readFile(place(), 'utf8'));
  } catch (problem) {
    if (problem.code === 'ENOENT') return null;
    await fs.rename(place(), `${place()}.${Date.now()}.old`).catch(() => {});
    return null;
  }
});

let writing = Promise.resolve();
ipcMain.handle('book:save', (_event, book) => {
  const write = async () => {
    await fs.mkdir(path.dirname(place()), { recursive: true });
    await fs.writeFile(`${place()}.new`, JSON.stringify(book, null, 2));
    await fs.rename(`${place()}.new`, place());
  };
  writing = writing.then(write, write);
  return writing;
});

ipcMain.handle('book:copy', (_event, words) => clipboard.writeText(String(words)));

function open() {
  const win = new BrowserWindow({
    width: 1000,
    height: 780,
    minWidth: 600,
    minHeight: 400,
    title: 'Tally Book',
    webPreferences: {
      preload: path.join(__dirname, 'preload.js'),
      contextIsolation: true,
      nodeIntegration: false,
      additionalArguments: [`--book-variant=${variant}`],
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
