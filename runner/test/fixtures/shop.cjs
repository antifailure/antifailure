const { app, BrowserWindow } = require('electron');

app.whenReady().then(() => {
  const window = new BrowserWindow({ show: false, webPreferences: { partition: 'shop' } });
  const origin = new URL(process.env.AF_BASE_URL).origin;
  window.webContents.session.webRequest.onBeforeRequest((request, done) => {
    done({ cancel: new URL(request.url).origin !== origin });
  });
  window.webContents.setWindowOpenHandler(() => ({ action: 'deny' }));
  return window.loadURL(process.env.AF_BASE_URL);
});
app.on('window-all-closed', () => app.quit());
