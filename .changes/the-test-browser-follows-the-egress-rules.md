# changed

The browser that runs your workflows now follows the egress rules in
`antifailure.yaml`, as your services do. Before this it could open any site on the
internet, and the report did not count it.

If a workflow uses a page on another host, such as a sign in page, add a rule for
that host with `mode: allow`. Without one the workflow fails, and its result names
the host and the rule to add. Other hosts a page asks for, such as fonts, are
reported as a warning.

On Kubernetes, `af` now also needs permission to create `pods/exec` in the
environment's namespace.
