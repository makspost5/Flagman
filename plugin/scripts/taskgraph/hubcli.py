"""`fm hub ...`: signing in to the team hub, its settings, and publishing graphs (hubsync)."""
from __future__ import annotations

import ipaddress
import os
import time
import urllib.parse
from pathlib import Path

from . import hubclient, hubhome
from .hubclient import HubError, HubFailure, clean

COMMANDS = ("login", "logout", "config", "publish", "link", "status", "unpublish", "sync",
            "pull", "migrate", "install", "start", "stop", "open", "uninstall", "backup", "restore",
            "autostart")
GRAPH_COMMANDS = ("publish", "link", "status", "unpublish", "pull")  # take TASK and --root
LOGIN_TIMEOUT = 10.0  # seconds per request while a person waits at the terminal
DEVICE_GRANT = "urn:ietf:params:oauth:grant-type:device_code"
_sleep = time.sleep  # tests replace these two
_now = time.monotonic


class HubUsage(Exception):
    """Bad `fm hub` command line: one line, exit 2."""


def run(args: list[str], out, err, user_agent: str, cwd: str = ".",
        root: str | None = None) -> int:
    command, rest = args[0], args[1:]
    if command in GRAPH_COMMANDS or command == "sync":
        from . import hubsync
        try:
            if command == "publish":
                return hubsync.publish(rest, cwd, root, out, err, user_agent)
            if command == "link":
                return hubsync.link(rest, cwd, root, out, err)
            if command == "status":
                return hubsync.status(rest, cwd, root, out, err)
            if command == "unpublish":
                return hubsync.unpublish(rest, cwd, root, out, err, user_agent)
            if command == "pull":
                from . import hubpull
                return hubpull.pull(rest, cwd, root, out, err, user_agent)
            if rest:
                raise HubUsage("sync takes no arguments")
            return hubsync.run_sync(user_agent, wait=True)
        except hubsync.HubUsage as exc:
            raise HubUsage(str(exc)) from None
    if command == "migrate":
        from . import hubmigrate, hubsync
        try:
            return hubmigrate.migrate(rest, cwd, out, err, user_agent)
        except hubsync.HubUsage as exc:
            raise HubUsage(str(exc)) from None
    if command in ("install", "start", "stop", "open", "uninstall", "backup", "restore", "autostart"):
        from . import hublocal
        try:
            if command == "install":
                return hublocal.install(rest, out, err, user_agent)
            if command == "start":
                return hublocal.start(rest, out)
            if command == "stop":
                return hublocal.stop(rest, out, err)
            if command == "autostart":
                return hublocal.autostart(rest, out)
            if command == "open":
                return hublocal.open_web(rest, out, user_agent)
            if command == "backup":
                return hublocal.backup_cmd(rest, out)
            if command == "restore":
                return hublocal.restore(rest, out, err, user_agent)
            return hublocal.uninstall(rest, out, err, user_agent)
        except hublocal.Usage as exc:
            raise HubUsage(str(exc)) from None
    if command == "login":
        return _login(rest, out, err, user_agent)
    if command == "logout":
        if rest:
            raise HubUsage("logout takes no arguments")
        return _logout(out, err, user_agent)
    return _config(rest, out)


def _client(url: str, config: dict | None, user_agent: str, timeout: float = LOGIN_TIMEOUT):
    return hubclient.Client(url, ca_file=(config or {}).get("ca_file"), timeout=timeout,
                            revive=_reviver(config, url), direct=_direct(url),
                            user_agent=user_agent)


def _direct(url: str) -> bool:
    """Send to url without a proxy: an address on this machine while a local hub is installed
    here. Decided by the address, not the settings, so that the old local hub's token is still
    revoked directly after fm moved to another hub or port."""
    host = (urllib.parse.urlsplit(url).hostname or "").lower()
    try:
        loopback = host == "localhost" or ipaddress.ip_address(host).is_loopback
    except ValueError:
        loopback = False
    if not loopback:
        return False
    from . import hublocal
    p = hublocal.paths()
    return p.env.exists() or p.bin.exists() or p.data.exists()  # data: also after uninstall


def _reviver(config: dict | None, url: str | None = None):
    """hublocal.reviver for the local hub only, without importing hublocal otherwise."""
    if not (config and config.get("local")) or (url and url != config.get("hub")):
        return None
    from . import hublocal
    return hublocal.reviver(config)


def _say(out, text: str) -> None:
    out.write(text + "\n")
    try:
        out.flush()  # the person must see the code while fm waits
    except (AttributeError, OSError, ValueError):
        pass


# ---------------------------------------------------------------- login


def _login(rest: list[str], out, err, user_agent: str) -> int:
    if len(rest) > 1:
        raise HubUsage("login takes one URL")
    config = hubhome.load_config()
    given = rest[0] if rest else (config or {}).get("hub")
    if not given:
        raise HubUsage("login needs the hub URL: fm hub login https://hub.example.com")
    try:
        url = hubclient.normalize_url(str(given))
    except ValueError as exc:
        where = "" if rest else " (hub in %s)" % hubhome.config_path()
        raise HubUsage("%s%s" % (exc, where)) from None
    if config and config.get("local") and url == config.get("hub"):
        from . import hublocal
        if hublocal.is_local(config):
            hublocal.start_hub(hublocal.paths())
            hublocal.login_by_key(url, user_agent)
            creds = hubhome.load_credentials() or {}
            login = (creds.get("user") or {}).get("login")
            _say(out, "ok: signed in to %s%s" % (url, " as @%s" % login if login else ""))
            _publish_notice(out)
            return 0
    client = _client(url, config, user_agent)
    _check_hub(client, url)
    if plain_http(url):
        err.write("warning: %s is plain http; your tokens travel unencrypted\n" % url)

    start = client.request("POST", "/api/v1/device/code", {})[1] or {}
    device_code = hubclient.check_token(start.get("device_code"), "device code")
    user_code = clean(start.get("user_code") or "", 32)
    page = start.get("verification_uri")
    if not user_code or not isinstance(page, str) or not page.lower().startswith(
            ("https://", "http://")):
        raise HubError(200, "bad_response", "the device code answer has no code or page")
    _say(out, "Open %s and enter the code %s" % (clean(page), user_code))
    complete = start.get("verification_uri_complete")
    if isinstance(complete, str) and complete.lower().startswith(("https://", "http://")):
        _say(out, "(or open %s)" % clean(complete))
    _say(out, "Check that the page shows this code, then confirm. Waiting...")

    try:
        token = _poll(client, device_code, start.get("interval"), start.get("expires_in"))
    except KeyboardInterrupt:
        raise HubFailure("login cancelled") from None
    access = hubclient.check_token(token.get("access_token"), "access token")
    refresh = hubclient.check_token(token.get("refresh_token"), "refresh token")
    user = hubclient.public_user(token["user"]) if isinstance(token.get("user"), dict) \
        else None

    old = _old_credentials()
    hubhome.save_credentials(url, user, refresh, access,
                             hubclient.expires_at(token.get("expires_in")))
    config = dict(config or {})
    config["hub"] = url
    hubhome.save_config(config)
    from . import hubstate
    hubstate.save_backoff(None)  # a sync paused for a missing sign-in may go now
    try:
        if hubstate.marked():
            hubstate.spawn()
    except Exception:
        pass  # signed in all the same; the next write starts the sync
    if old and old.get("refresh_token") != refresh:
        _revoke_quietly(old, config, user_agent)
    who = ""
    if user and user.get("login"):
        who = " as @%s" % user["login"] + (" (%s)" % user["name"] if user.get("name") else "")
    _say(out, "ok: signed in to %s%s" % (url, who))
    _publish_notice(out)
    return 0


def _publish_notice(out) -> None:
    """Under publish=auto a new graph goes to the hub by itself: say so where the hub is set."""
    if hubhome.publish_policy(hubhome.load_config()) == "auto":
        _say(out, hubhome.PUBLISH_AUTO_LINE)


def plain_http(url: str) -> bool:
    """http:// to anything but this machine."""
    if not url.startswith("http:"):
        return False
    host = urllib.parse.urlsplit(url).hostname or ""
    if host == "localhost":
        return False
    try:
        return not ipaddress.ip_address(host).is_loopback
    except ValueError:  # a name: 127.hub.corp is not this machine
        return True


def _check_hub(client: hubclient.Client, url: str) -> None:
    """GET /api/v1/info: the URL is a Flagman hub that speaks this protocol."""
    try:
        _, info, _ = client.request("GET", "/api/v1/info")
    except HubError as exc:
        if exc.code in ("not_found", "bad_response", "method_not_allowed", "redirect"):
            raise HubFailure("%s does not look like a Flagman hub (%s)" % (url, exc)) from None
        raise
    if not isinstance(info, dict) or "api" not in info:
        raise HubFailure("%s does not look like a Flagman hub (no api in /api/v1/info)" % url)
    api = info["api"]
    if api != hubclient.API or isinstance(api, bool):
        raise HubFailure("%s speaks hub protocol %s; this fm speaks %d: update the plugin"
                         % (url, clean(api, 20), hubclient.API))


def _poll(client: hubclient.Client, device_code: str, interval, expires_in) -> dict:
    """POST /api/v1/token every `interval` seconds until the person confirms (RFC 8628)."""
    interval = interval if _is_int(interval) and interval > 0 else 5
    lifetime = expires_in if _is_int(expires_in) and expires_in > 0 else 600
    deadline = _now() + lifetime
    pause = 0  # a network error waits longer each time, up to a minute
    while True:
        _sleep(interval + pause)
        if _now() > deadline:
            raise HubFailure("the code expired before it was confirmed; run fm hub login again")
        try:
            _, body, _ = client.request("POST", "/api/v1/token", {
                "grant_type": DEVICE_GRANT, "device_code": device_code})
            return body or {}
        except HubError as exc:
            if exc.code == "authorization_pending":
                pause = 0
                continue
            if exc.code == "slow_down":
                interval += 5
                continue
            if exc.code == "access_denied":
                raise HubFailure("the sign-in was declined on the hub page") from None
            if exc.code == "expired_token":
                raise HubFailure("the code expired before it was confirmed; "
                                 "run fm hub login again") from None
            if exc.status in (429, 503) or exc.status >= 500:
                pause = min(60, pause * 2 or interval)
                continue
            raise
        except hubclient.HubUnreachable:
            pause = min(60, pause * 2 or interval)


def _is_int(value) -> bool:
    return isinstance(value, int) and not isinstance(value, bool)


# ---------------------------------------------------------------- logout


def _old_credentials() -> dict | None:
    try:
        return hubhome.load_credentials()
    except hubhome.HomeError:
        return None  # unreadable: nothing to revoke, the new file replaces it


def _revoke(creds: dict, config: dict | None, user_agent: str) -> None:
    hub = creds.get("hub") or (config or {}).get("hub")
    if not hub:
        raise HubFailure("the credentials do not say which hub they are for")
    client = _client(hub, config, user_agent, timeout=5.0)
    client.request("POST", "/api/v1/token/revoke", {"token": creds["refresh_token"]})


def _revoke_quietly(creds: dict, config: dict | None, user_agent: str) -> None:
    try:
        _revoke(creds, config, user_agent)
    except HubFailure:
        pass  # the old sign-in expires on its own; the new one already works


def _logout(out, err, user_agent: str) -> int:
    try:
        creds = hubhome.load_credentials()
    except hubhome.HomeError:
        hubhome.delete_credentials()
        _say(out, "ok: signed out (the credentials could not be read, so nothing was revoked)")
        return 0
    if creds is None:
        _say(out, "ok: not signed in")
        return 0
    problem = None
    try:
        _revoke(creds, hubhome.load_config(), user_agent)
    except HubFailure as exc:
        problem = exc
    hubhome.delete_credentials()
    if problem is not None:
        err.write("error: signed out on this machine, but the hub did not revoke the token "
                  "(%s); revoke it on the hub's web page\n" % problem)
        return 1
    _say(out, "ok: signed out of %s" % creds.get("hub"))
    return 0


# ---------------------------------------------------------------- config


def _config(rest: list[str], out) -> int:
    config = hubhome.load_config()
    if not rest:
        if config is None:
            _say(out, "the hub is off (no %s); turn it on with: fm hub login URL"
                 % hubhome.config_path())
            return 0
        for key in hubhome.CONFIG_KEYS:
            value = config.get(key)
            if key == "notes":
                value = hubhome.notes_policy(config)
            elif key == "publish":
                value = hubhome.publish_policy(config)
            _say(out, "%s=%s" % (key, "" if value is None else value))
        return 0
    changes: dict = {}
    for arg in rest:
        key, sep, value = arg.partition("=")
        if not sep:
            raise HubUsage("config takes KEY=VALUE (keys: notes, publish, ca_file)")
        if key in changes:
            raise HubUsage("'%s=' given more than once" % key)
        changes[key] = _config_value(key, value)
    config = dict(config or {})
    for key, value in changes.items():
        if value is None:
            config.pop(key, None)
        else:
            config[key] = value
    hubhome.save_config(config)
    _say(out, "ok: " + ", ".join("%s=%s" % (k, "" if v is None else v)
                                 for k, v in changes.items()))
    return 0


def _config_value(key: str, value: str):
    if key == "notes":
        if value not in hubhome.NOTES_POLICIES:
            raise HubUsage("notes must be one of: %s" % ", ".join(hubhome.NOTES_POLICIES))
        return value
    if key == "publish":
        if value not in hubhome.PUBLISH_POLICIES:
            raise HubUsage("publish must be one of: %s"
                           % ", ".join(hubhome.PUBLISH_POLICIES))
        return value
    if key == "ca_file":
        if value == "":
            return None
        path = Path(os.path.expanduser(value)).resolve()
        if not path.is_file():
            raise HubUsage("ca_file: no such file: %s" % path)
        hubclient._ssl_context(str(path))  # a PEM file Python can load, or HubFailure now
        return str(path)
    if key == "hub":
        raise HubUsage("the hub URL is set by: fm hub login URL")
    raise HubUsage("unknown key '%s' (keys: notes, publish, ca_file)" % key)
