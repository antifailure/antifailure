# added

A pull request that changed one sentence on the website waited for the engine's
tests and the Windows tests, which cannot read a file under `www/`. A new tool,
`tools/websiteonly`, says whether a pull request holds nothing but the website,
and answers everything whenever it has a doubt. On a yes, the checks `engine`,
`engine on Windows` and `runner on Windows` accept that the long tests did not
run, for that reason and no other. Every other check runs as before. Only a
pull request into the default branch can get that answer. After the merge of one
that did not wait, the Windows tests run on main.
