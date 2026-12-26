# fixed

A mock answer is now filled in once. A mock used to copy the whole answer again for each
placeholder in it, and it also looked for placeholders in the text your application sent.
One request of 1 MB with many of them took 13 seconds and copied 62 GB. The answers are
the same as before.
