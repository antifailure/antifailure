const { app, BrowserWindow, ipcMain } = require('electron');
const { appendFileSync, existsSync, readFileSync, writeFileSync } = require('node:fs');
const { join } = require('node:path');

let window;
app.whenReady().then(() => {
  const profile = app.getPath('userData');
  const order = join(profile, 'order.txt');
  const previous = existsSync(order) ? readFileSync(order, 'utf8') : null;
  ipcMain.on('order', (event, choice, stored) => {
    const receipt = previous || stored ? 'Order already placed'
      : choice === 'Pickup' || (choice === 'Delivery' && process.env.REPAIRED === 'yes')
        ? 'Order confirmed' : 'Order declined';
    writeFileSync(order, choice);
    appendFileSync(process.env.ORDER_LOG, JSON.stringify({
      profile, previous, stored, choice, receipt,
    }) + '\n');
    event.returnValue = receipt;
  });
  window = new BrowserWindow({ webPreferences: { preload: join(__dirname, 'preload.cjs') } });
  window.loadFile(join(__dirname, 'index.html'));
});
app.on('window-all-closed', () => app.quit());
