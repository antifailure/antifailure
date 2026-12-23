set -u
python3 .m2/mutate.py > /tmp/m2-mut.txt 2>&1; grep -v ^caught /tmp/m2-mut.txt; grep -c ^caught /tmp/m2-mut.txt
E=/tmp/m2-electron; test -x $E/node_modules/electron/dist/electron || { npm install --prefix $E electron@45.8.2 >/dev/null 2>&1; node $E/node_modules/electron/install.js; }
export AF_ELECTRON_BINARY=$E/node_modules/electron/dist/electron
timeout 500 xvfb-run -a -s "-screen 0 1600x1200x24" node --experimental-strip-types --no-warnings .m2/others.ts 2>&1 | grep -v asked | tail -40
