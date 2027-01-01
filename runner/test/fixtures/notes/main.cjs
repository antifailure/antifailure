const { app, BrowserWindow } = require('electron');

const base = process.env.AF_BASE_URL;
const provider = process.env.NOTES_PROVIDER;
for (const url of [base, provider].filter(Boolean)) {
  if (!/^http:\/\/127\.0\.0\.1:\d+$/.test(url)) throw Error('Notes needs a local server.');
}

let win;
app.whenReady().then(() => {
  win = new BrowserWindow({ width: 900, height: 700, webPreferences: { partition: 'notes' } });
  win.webContents.session.webRequest.onBeforeRequest((request, reply) => {
    reply({ cancel: new URL(request.url).origin !== base });
  });
  win.webContents.setWindowOpenHandler(({ url }) => {
    if (url === base + '/crash') setImmediate(() => win.webContents.forcefullyCrashRenderer());
    if (url === base + '/login' && provider) {
      const login = new BrowserWindow({ webPreferences: { partition: 'login' } });
      login.webContents.setWindowOpenHandler(() => ({ action: 'deny' }));
      login.webContents.session.webRequest.onBeforeRequest((request, reply) => {
        reply({ cancel: new URL(request.url).origin !== provider });
      });
      login.loadURL(provider);
    }
    return { action: 'deny' };
  });
  win.loadURL(base + '/?broken=' + process.env.NOTES_BROKEN);
});
app.on('window-all-closed', () => app.quit());
