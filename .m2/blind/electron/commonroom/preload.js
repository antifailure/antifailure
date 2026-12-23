const { contextBridge } = require('electron');

const given = (name) => {
  const found = process.argv.find((part) => part.startsWith(`--${name}=`));
  return found ? found.slice(name.length + 3) : '';
};

contextBridge.exposeInMainWorld('commonroom', {
  base: given('room-base'),
  variantB: given('room-variant') === 'buggy',
});
