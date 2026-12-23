# internal

The slowest tests of the test browser run side by side.

Two files took nearly five minutes, because the tests of one file run one after
another. The same 32 pages, with and without their defects, are now dealt out to
eight files. A test holds that every page is in one of them.
