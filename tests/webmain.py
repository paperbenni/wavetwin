"""NiceGUI User-simulation entrypoint.

pytest runs this file through runpy for every user test. The scenario fixture
prepares WAVETWIN_TEST_WORKDIR and seeds a library there before the user
fixture starts this entrypoint.
"""

from __future__ import annotations

import os
from pathlib import Path

from nicegui import ui

from wavetwin.library import LibraryManager
from wavetwin.web import register_web

_workdir = Path(os.environ.get("WAVETWIN_TEST_WORKDIR", "/tmp/wavetwin-ui-test"))
_manager = LibraryManager(_workdir / "data")
register_web(_manager, access_key=None, session_secret=b"ui-test-session-secret")
ui.run(
    host="127.0.0.1",
    port=0,
    show=False,
    reload=False,
    title="Wave Twin",
    storage_secret="ui-test-storage-secret",
    reconnect_timeout=30,
    uvicorn_logging_level="warning",
)
