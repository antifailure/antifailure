# security

The pages and requests listed in a workflow result no longer carry query values, fragments or tokens in a path. A magic link token, a one-time code or an OAuth code that appeared in an address is now reduced to the parameter names, and the sign-in step is not listed at all. The engine reduces the same way again before storing a report, so an older runner cannot put a value in it.
