"""Settings for the unit tests, which need no database.

config.settings refuses to start without DATABASE_URL, and that is right for the
service. The tests here stop before the database, and pytest-django fails any
test that opens a connection without asking for one, so this address is never
used.
"""

import os

os.environ.setdefault("DATABASE_URL", "postgresql://nobody@localhost:1/unused")

from .settings import *  # noqa: E402, F403
