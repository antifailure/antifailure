# fixed

`af runner install` said "Ready" on a host where the browser could not start.

On a fresh Ubuntu machine Chromium installed and could not run, because libatk and other system libraries were missing, and the failure surfaced later as Playwright's own message in a blocked `af test`. The install now launches the browser headless and opens a blank page before it says Ready. When that fails it names the libraries `ldd` reports as missing and the command that installs them for the distribution it finds (`sudo npx playwright install-deps chromium` on Debian and Ubuntu), and exits non zero. `af runner check` and `af doctor` run the same launch.
