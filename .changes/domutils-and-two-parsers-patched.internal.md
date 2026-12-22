# security

Six advisories against domutils and postcss-selector-parser were published and
every pull request went red on them. The versions that fix them are taken in the
docs and the site. That also reaches the fixed css-what in the site, so the four
advisories that had been accepted there, on the argument that no published chain
reached the fix, are not accepted any more.

Both sites build to the same bytes as before, and all 121 SVG files and six
stylesheets written to exercise the selectors come out of svgo unchanged.

The Django example moves to 5.2.20, which fixes fifteen advisories, one of
them critical.
