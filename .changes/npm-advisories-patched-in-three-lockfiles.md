# fixed

The Security workflow's npm advisories job was red because three lockfiles held
packages with published advisories.

The docs site carried css-what 7.0.0 (three advisories about deeply nested
selectors and unescaped delimiters), the marketing site carried dompurify
3.4.17 (two template expression bypasses) and the control plane carried
cross-spawn 7.0.6 (three Windows command and argument injection advisories,
one critical). Each is now on a patched release: css-what 8.1.0, dompurify
3.5.1 and cross-spawn 7.1.2. The docs site pins css-what with an override,
because svgo and css-select still ask for the 7.x line. Nothing was added to
`.npmaudit.yaml`.
