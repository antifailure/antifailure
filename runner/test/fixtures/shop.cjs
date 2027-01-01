const { app, BrowserWindow } = require('electron');

app.whenReady().then(() => {
  const window = new BrowserWindow({ show: false });
  return window.loadURL(process.env.AF_BASE_URL);
});
app.on('window-all-closed', () => app.quit());
