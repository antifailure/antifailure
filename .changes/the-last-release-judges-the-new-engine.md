# added

A change to the engine has to prove that the engine can still say no.

Antifailure checks its own pull requests with the engine from the pull request.
A change that made every run pass would have passed itself. Now the changed
engine runs on code with three bugs planted in it, and a judge taken from main
wants each one stopped for the right reason. Every night the engine on main is
also compared with a week old published `af` on the same code. For that, the last
build of each of the last seven days stays available beside the newest three.
