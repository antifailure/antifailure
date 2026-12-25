# changed

The browser that runs your workflows now follows the egress rules in
`antifailure.yaml`, as your services do. Before this it could open any site on the
internet, and the report did not count it.

If your pages load a sign in, a payment form or a script from another host, add a
rule for that host with `mode: allow`. A rule for `api.stripe.com` does not cover
`js.stripe.com`. A workflow that is kept from a host does not pass, and its result
opens with the host and the rule. The report lists all such hosts as one block to
paste. Other hosts a page asks for, such as fonts, are a warning.

The report also says when a page sends a credential of its own to a provider's
sandbox.

A page can no longer reach other ports of the machine that runs the test.

On Kubernetes, `af` now also needs permission to create `pods/exec` in the
environment's namespace.
