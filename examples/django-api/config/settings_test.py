"""Settings for the tests.

config.settings refuses to start without DATABASE_URL, and that is right for the
service. Most tests here stop before the database, so they get an address that
nothing listens on. The one that needs a database is skipped when it sees it.
"""

import os

NO_DATABASE = "postgresql://nobody@localhost:1/unused"
os.environ.setdefault("DATABASE_URL", NO_DATABASE)

from .settings import *  # noqa: E402, F403
