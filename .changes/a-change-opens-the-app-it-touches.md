# added

- In a project with more than one web service, the interface inspection opens every
  one the change can reach, and not only the first in `antifailure.yaml`. One is left
  out only when every changed file belongs elsewhere and nothing in it uses one of
  them, and the report names it with the reason. When nothing says which service a
  changed file belongs to, all of them are opened. When every Dockerfile can be read
  and none copies the file, only the first one is opened. A file that could not be read
  counts as one that may use the change. Each one opened has the full
  `ui.duration`, so such a run can take longer than before. A project with one web
  service sees no change.

# changed

- When `policy.coverage.min_ratio` is set and no route was found in the service the
  workflows open, `af ci` now says that it could not tell. It used to pass without a
  word about the minimum.

# fixed

- The name of a changed file could begin a line of its own in the log of `af ci`,
  which GitHub reads as a command. A progress line is now always one line, without
  control characters.
