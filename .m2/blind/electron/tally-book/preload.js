const { contextBridge, ipcRenderer } = require('electron');

contextBridge.exposeInMainWorld('tally', {
  variantB: process.argv.includes('--book-variant=buggy'),
  load: () => ipcRenderer.invoke('book:load'),
  save: (book) => ipcRenderer.invoke('book:save', book),
  copy: (words) => ipcRenderer.invoke('book:copy', words),
});
