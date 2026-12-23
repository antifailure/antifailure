# fixed

- In a repository with two web services, a change to one application's page sent
  the interface inspection to the page of the same name in the other, and the
  route count mixed the pages of both. Each page now belongs to the service that
  serves it, read from the service's folder and from what its Dockerfile copies.
  A project with one web service sees no change.
