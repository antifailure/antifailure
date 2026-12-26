# fixed

`af change` read `requirements.txt` as documentation, so a change to it selected no
check. It is now read as a dependency, and so are `constraints.txt`, names such as
`requirements-dev.txt` and `dev-requirements.txt`, and `.txt` files in a folder
named `requirements` or `constraints`.
