const { ipcRenderer } = require('electron');

window.addEventListener('DOMContentLoaded', () => {
  const stored = localStorage.getItem('order');
  for (const button of document.querySelectorAll('button')) {
    button.onclick = () => {
      const choice = button.textContent;
      localStorage.setItem('order', choice);
      document.body.textContent = ipcRenderer.sendSync('order', choice, stored);
    };
  }
});
