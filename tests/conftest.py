"""Keep local credentials out of the offline suite and fail on skipped tests."""

import os

import pytest

os.environ["PYTHON_DOTENV_DISABLED"] = "1"


def pytest_sessionfinish(session: pytest.Session, exitstatus: int) -> None:
    """A required check must run every selected test."""
    reporter = session.config.pluginmanager.get_plugin("terminalreporter")
    if exitstatus == 0 and reporter is not None and reporter.stats.get("skipped"):
        session.exitstatus = pytest.ExitCode.TESTS_FAILED
