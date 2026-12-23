# security

A web address in the text of a page became a link in the pull request comment. GitHub makes a link of any bare address, so a page or a change could place its own link in our comment. Addresses that start with a scheme such as `https`, addresses that start with `www.`, and mail addresses in quoted text are now shown as text. Control characters and hidden formatting characters are left out, because they can hide words or turn a line around. Links to our own documentation still work, and the JSON report is unchanged.
