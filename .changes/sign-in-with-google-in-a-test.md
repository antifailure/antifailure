# added

Antifailure can now test an app whose only way in is "Continue with Google". It also
works for GitHub, and for a company login that uses OpenID Connect.

Set `login: google`, `login: github` or `login: oidc` for a persona. Inside the
environment Antifailure answers at the provider's own addresses, so your app's sign
in code runs unchanged. You need no account at the provider and no real client
secret. Nothing is sent to the real provider.

The personas guide has an example.
