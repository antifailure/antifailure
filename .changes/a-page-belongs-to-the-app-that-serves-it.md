# fixed

- In a repository with two web services, a change to one application's page sent
  the interface inspection to the page of the same name in the other, and the
  route count mixed the pages of both. Each page now belongs to the service that
  serves it, read from the service's folder and from what its Dockerfile copies.
  The share of routes a run reached is now counted over the service the run opens,
  and the report names the routes of the others as not counted. In such a
  repository the share can rise, because pages no run could open no longer lower
  it, and it can fall, because a visit no longer counts for a page of the other
  application. If you set `min_ratio`, choose it from the share that
  `af coverage --refresh` prints. A project with one web service sees no change.
- A run always opens the first web service in `antifailure.yaml`. On Kubernetes,
  `af up` and the rolling deploy check could open another one that had started
  earlier. On every runtime, when the first one had no address, the next one was
  opened in its place, and its pages were compared with the wrong list. The run
  now says that there is nothing to open.
