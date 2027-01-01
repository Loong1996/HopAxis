"""Complete a real first-run password rotation on a temporary controller."""

import secrets
import time


def finish_installation(request, initial):
    status = request("setup/status")
    assert status["pending"] and status["defaults"]["required"]
    current = request("database/health")
    assert current["health"]["code"] == "ok"
    password = secrets.token_urlsafe(24)
    result = request(
        "setup/finish",
        {
            "password": initial,
            "new_password": password,
            "confirm": True,
            "pending": True,
            "driver": current["driver"],
            "profile": current.get("profile", ""),
            "revision": current["revision"],
            "apps_revision": request("apps")["revision"],
        },
    )
    assert result["relogin"]
    # The server explicitly closes all active admin sessions and reopens the
    # database after setup. Retry only login, never the password change.
    deadline = time.monotonic() + 16
    while True:
        try:
            request("login", {"password": password})
            break
        except (OSError, RuntimeError, AssertionError):
            if time.monotonic() >= deadline:
                raise
            time.sleep(0.25)
    status = request("setup/status")
    assert not status["pending"] and not status["defaults"]["required"]
    return password
