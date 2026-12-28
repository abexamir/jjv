#!/usr/bin/env python3
"""jjv - command-line client for JumpJump VPN: local SOCKS5 proxy, split routing, export.

The app is never launched. `jjv login` authenticates your account, `jjv connect <code>`
fetches a server and serves it as a local SOCKS5 proxy with your own split-routing
rules - no app window, no system-wide VPN. (`jjv sync`, which captures a connection made
in the app, still exists as a fallback.)

JumpJump servers use a proprietary obfuscation ("finalmask") that only the app's own
core speaks, so nodes run in "native" mode: jjv hosts the app's embedded core (via
jjv-core) both for the signed API and for the masked tunnel. The app *binary* must be
installed; it just never runs. `jjv export` only works for the rare node that also has a
standard outbound.
"""
import argparse
import getpass
import hashlib
import ipaddress
import json
import os
import plistlib
import re
import signal
import socket
import subprocess
import sys
import time
import urllib.request
from pathlib import Path
from urllib.parse import quote, urlencode

HOME = Path.home()
HOST_OS = {"darwin": "macos", "linux": "linux"}.get(
    sys.platform, "windows" if os.name == "nt" else sys.platform)
WIN = HOST_OS == "windows"


def _base(var, *fallback):
    return Path(os.environ[var]) if os.environ.get(var) else Path(*fallback)


# Config/state/data dirs: XDG on Linux, %APPDATA%/%LOCALAPPDATA% on Windows, same paths
# on macOS. Each overridable by env.
if WIN:
    _cfg = _base("APPDATA", HOME, "AppData", "Roaming")
    _dat = _base("LOCALAPPDATA", HOME, "AppData", "Local")
    CONF, STATE, SHARE = _cfg / "jjv", _dat / "jjv" / "state", _dat / "jjv"
else:
    CONF = _base("XDG_CONFIG_HOME", HOME, ".config") / "jjv"
    STATE = _base("XDG_STATE_HOME", HOME, ".local", "state") / "jjv"
    SHARE = _base("XDG_DATA_HOME", HOME, ".local", "share") / "jjv"
NODES = CONF / "nodes"
SETTINGS = CONF / "config.json"
RUNCONF, PIDFILE, LOG = STATE / "run.json", STATE / "xray.pid", STATE / "xray.log"
XRAY = SHARE / "bin" / ("xray.exe" if WIN else "xray")
# Native mode: host the app's own masked core (xray fork with finalmask) via jjv-core.
NATIVE = CONF / "native"
APICONF = CONF / "apiconfig.json"   # ApiServiceUpdateConfig argument (API endpoints + deviceId)
DEVICE = CONF / "device.json"       # persisted device identity block
SESSION = CONF / "session.json"     # {authorization, token, username, accountRole, ...}
CRYPTO = CONF / "crypto.json"       # signed-API keys {req_key, resp_key, crypto_key_hdr}; LOCAL only
COREGW = SHARE / ("jjv-core.exe" if WIN else "jjv-core")
APIGW = SHARE / "bin" / ("jjv-api.exe" if WIN else "jjv-api")  # pure-Go signed-API client (no core)
CORE_ASSETS = SHARE / "assets"
CORE_PID, CORE_LOG, CORE_JOB = STATE / "core.pid", STATE / "core.log", STATE / "core.job.json"
CORE_PORT = 15490  # where the masked core's SOCKS listens; stock xray chains into it

# Two ways jjv drives the core. On macOS it hosts the embedded library via the `jjv-core`
# subprocess (one-shot `api` calls + a long-running tunnel job). On Windows the core ships
# as a standalone daemon (`xvpnsdk.exe`, a Fiber HTTP/JSON server) that serves BOTH the
# signed API and the masked tunnel over localhost HTTP; jjv drives it with plain HTTP.
# Set JJV_CORE_URL to drive an already-running daemon (e.g. the Windows core under Wine);
# otherwise on Windows jjv launches and manages JJV_CORE_BIN (the client's xvpnsdk.exe).
CORE_URL = os.environ.get("JJV_CORE_URL")
DAEMON = bool(CORE_URL) or WIN
CORE_BIN = Path(os.environ["JJV_CORE_BIN"]) if os.environ.get("JJV_CORE_BIN") else SHARE / "xvpnsdk.exe"
DAEMON_PID, DAEMON_PORT = STATE / "daemon.pid", STATE / "daemon.port"

# Open-source data plane. A patched xray-core (upstream v26.9.9 + the three vmess deltas the
# JumpJump servers require, built by xray/build.sh) speaks the servers' protocol directly, so
# the tunnel runs on an ordinary native binary with no proprietary core. It is a drop-in for
# the masked core: it runs the node's coreConfig and serves the same masked SOCKS on CORE_PORT.
# Chosen automatically where no proprietary core is runnable (e.g. Linux); force either way
# with JJV_DATAPLANE=xray or =core. Point JJV_XRAY_CORE_BIN at the binary, or drop it in bin/.
XRAY_CORE = (Path(os.environ["JJV_XRAY_CORE_BIN"]) if os.environ.get("JJV_XRAY_CORE_BIN")
             else SHARE / "bin" / ("xray-jjv.exe" if WIN else "xray-jjv"))
XRAY_CORE_PID = STATE / "xraycore.pid"
XRAY_CORE_CONF = STATE / "xraycore.json"
XRAY_CORE_LOG = STATE / "xraycore.log"

# The installed app that carries the platform's core. Paths and the platform/channel
# tags the server expects are the macOS defaults (the only core jjv currently hosts);
# override via env to point at another install or to port to another platform's core.
APP = "app.jumpjumpvpn.jumpjumpvpn"
_APP_DEFAULTS = {"macos": "/Applications/jumpjumpvpn.app"}
APP_BUNDLE = os.environ.get("JJV_APP", _APP_DEFAULTS.get(HOST_OS, ""))
APP_INFO = APP_BUNDLE + "/Contents/Info.plist"
ASSETS = APP_BUNDLE + "/Contents/Resources/assets"
CORE_LIB = os.environ.get("JJV_CORE_LIB", (
    APP_BUNDLE + "/Contents/PlugIns/jumpjumpvpn.service.appex/Contents/MacOS/jumpjumpvpn.service"
    if HOST_OS == "macos" else ""))
_PLATFORM_TAGS = {"macos": ("desktop-macos", "apple"),
                  "linux": ("desktop-linux", "official"),
                  "windows": ("desktop-windows", "official")}
PLATFORM_TAG = os.environ.get("JJV_PLATFORM") or _PLATFORM_TAGS.get(HOST_OS, ("desktop-" + HOST_OS, "official"))[0]
CHANNEL_TAG = os.environ.get("JJV_CHANNEL") or _PLATFORM_TAGS.get(HOST_OS, (None, "official"))[1]
GROUP_PLIST = HOME / f"Library/Group Containers/group.{APP}/Library/Preferences/group.{APP}.plist"
APP_PLIST = HOME / f"Library/Containers/{APP}/Data/Library/Preferences/{APP}.plist"
# Where the app stores its Flutter prefs (deviceId, apiGroupConfig, groupInfos).
APP_PREFS = Path(os.environ["JJV_PREFS"]) if os.environ.get("JJV_PREFS") else APP_PLIST
PROXY_PROTOCOLS = ("vless", "vmess", "trojan", "shadowsocks")
DEFAULTS = {"node": None, "listen": "127.0.0.1", "port": 1080, "default": "proxy", "rules": []}
ACTIONS = ("proxy", "direct", "block")


def die(msg):
    sys.exit(f"jjv: {msg}")


def write_private(path, data):
    path.parent.mkdir(parents=True, exist_ok=True, mode=0o700)
    tmp = path.with_name(path.name + ".tmp")
    fd = os.open(str(tmp), os.O_WRONLY | os.O_CREAT | os.O_TRUNC, 0o600)
    with os.fdopen(fd, "w") as f:
        json.dump(data, f, indent=2, ensure_ascii=False)
    os.replace(str(tmp), str(path))


def settings():
    s = dict(DEFAULTS, rules=[])
    if SETTINGS.exists():
        s.update(json.loads(SETTINGS.read_text()))
    return s


def read_plist(path):
    try:
        with open(path, "rb") as f:
            return plistlib.load(f)
    except FileNotFoundError:
        die(f"app data not found ({path.name}); open the JumpJump VPN app and log in first")
    except PermissionError:
        die("macOS blocked access to the app's data; allow your terminal under Privacy & Security")


def read_app_prefs():
    """The installed app's stored Flutter prefs (deviceId, apiGroupConfig, groupInfos),
    as a flat dict of 'flutter.<key>' -> value. macOS keeps them in a plist; other
    platforms keep a shared_preferences JSON (point JJV_PREFS at it)."""
    if APP_PREFS.suffix == ".plist":
        return read_plist(APP_PREFS)
    try:
        data = json.loads(APP_PREFS.read_text())
    except FileNotFoundError:
        die("app prefs not found; set JJV_PREFS to the app's shared_preferences file "
            "(open the app once so it exists)")
    # Flutter's shared_preferences JSON stores keys already prefixed with 'flutter.'
    return data


def servers():
    return [json.loads(x)["group"] for x in read_app_prefs().get("flutter.groupInfos", [])]


# ---------- nodes ----------

def slug(text):
    return re.sub(r"[^a-z0-9]+", "-", text.lower()).strip("-") or "node"


def load_node(name=None):
    name = name or settings()["node"]
    if not name:
        die("no node selected; run `jjv sync`")
    path = NODES / f"{slug(name)}.json"
    if not path.exists():
        die(f"no saved node '{name}'; see `jjv nodes`")
    return json.loads(path.read_text())


def open_app():
    if subprocess.run(["open", "-b", APP]).returncode:
        die("could not open the JumpJump VPN app")


def poll(check, timeout=600, note=None):
    end = time.time() + timeout
    try:
        while time.time() < end:
            if check():
                if note:
                    print()
                return
            if note:
                print(".", end="", flush=True)
            time.sleep(1)
    except KeyboardInterrupt:
        die("cancelled")
    die("timed out; nothing happened in the app")


def logged_in():
    return APP_PLIST.exists() and bool(read_plist(APP_PLIST).get("flutter.alreadyLogin"))


# ---------- app-independent API (drives the core's own signed API client) ----------
# The core does all crypto/signing/transport; jjv supplies the logical request.
# See AGENTS.md "App-independent API" for the full schema.

ENVELOPE_FIELDS = ("deviceId", "appVer", "channel", "lang", "platform", "productId",
                   "deviceModel", "deviceOs", "fingerprintRawDatas", "routerUserGeo")
PAYLOAD_FIELDS = ("productId", "platform", "channel", "appVer", "lang", "deviceId",
                  "deviceModel", "deviceOs", "deviceInfoV2", "fingerprintRawDatas",
                  "routerUserGeo", "useOtherVpn")


def core_env():
    """Environment for the jjv-core host: tells it which core library to load."""
    e = dict(os.environ)
    if CORE_LIB:
        e["JJV_CORE_LIB"] = CORE_LIB
    return e


# ---------- core daemon (Windows: xvpnsdk.exe over HTTP) ----------
# Routes are /api/<snake_case of the core's on<Name>HttpHandler>. The request body is the
# payload at top level (JSON); the reply is {"data": ..., "success": true} or
# {"errorMessage": ..., "success": false}. init_global_logger is the one call that wraps
# its argument as {"config": "<json string>"}.
_configured = False


def daemon_base():
    if CORE_URL:
        return CORE_URL.rstrip("/")
    try:
        return "http://127.0.0.1:%d" % int(DAEMON_PORT.read_text())
    except (FileNotFoundError, ValueError):
        return "http://127.0.0.1:8600"


def daemon_call(route, obj, timeout=90):
    """POST one core route and return its `data` (or raise with the core's message)."""
    req = urllib.request.Request(
        daemon_base() + "/api/" + route, data=json.dumps(obj).encode(),
        headers={"Content-Type": "application/json"}, method="POST")
    with urllib.request.urlopen(req, timeout=timeout) as f:
        r = json.loads(f.read().decode())
    if not r.get("success"):
        raise RuntimeError(r.get("errorMessage") or "core error")
    return r.get("data")


def daemon_alive():
    try:
        daemon_call("get_device_id", {}, timeout=4)
        return True
    except Exception:
        return False


def daemon_device_id():
    return daemon_call("get_device_id", {}, timeout=10)


def ensure_daemon():
    """Make sure a core daemon is up and configured (logger + API endpoints). Returns the
    base URL. External daemons (JJV_CORE_URL) are used as-is; otherwise jjv launches and
    tracks CORE_BIN via a pidfile, like it does the macOS core."""
    global _configured
    if not daemon_alive():
        if CORE_URL:
            die(f"no core daemon at {CORE_URL}; start the core, e.g. "
                f"`xvpnsdk.exe -http_addr {CORE_URL.split('//')[-1]}`")
        if not CORE_BIN.exists():
            die(f"core daemon not found at {CORE_BIN}; set JJV_CORE_BIN to the installed "
                "client's xvpnsdk.exe")
        port = free_port()
        STATE.mkdir(parents=True, exist_ok=True, mode=0o700)
        with open(STATE / "daemon.out", "w") as out:
            os.chmod(STATE / "daemon.out", 0o600)
            p = subprocess.Popen([str(CORE_BIN), "-http_addr", f"127.0.0.1:{port}"],
                                 stdin=subprocess.DEVNULL, stdout=out, stderr=out,
                                 start_new_session=True)
        DAEMON_PORT.write_text(str(port))
        DAEMON_PID.write_text(str(p.pid))
        for _ in range(100):
            if p.poll() is not None:
                die("the core daemon exited at startup:\n"
                    + (STATE / "daemon.out").read_text()[-600:])
            if daemon_alive():
                break
            time.sleep(0.1)
        else:
            die("the core daemon did not answer on its port")
        _configured = False
    if not _configured:
        daemon_call("init_global_logger", {"config": json.dumps({"logLevel": "warning"})})
        if APICONF.exists():
            daemon_call("api_service_update_config", json.loads(APICONF.read_text()))
        _configured = True
    return daemon_base()


def daemon_pid():
    try:
        pid = int(DAEMON_PID.read_text())
    except (FileNotFoundError, ValueError):
        return None
    return pid if daemon_alive() else None


def stop_daemon():
    pid = daemon_pid()
    if pid and not CORE_URL:
        try:
            os.kill(pid, signal.SIGTERM)
        except OSError:
            pass
    DAEMON_PID.unlink(missing_ok=True)
    DAEMON_PORT.unlink(missing_ok=True)


def free_port():
    s = socket.socket()
    s.bind(("127.0.0.1", 0))
    port = s.getsockname()[1]
    s.close()
    return port


def device():
    if not DEVICE.exists():
        die("no device identity; run `jjv bootstrap` (needs the app installed)")
    return json.loads(DEVICE.read_text())


def device_payload(**extra):
    d = device()
    p = {k: d[k] for k in PAYLOAD_FIELDS if k in d}
    p.update(extra)
    return p


def crypto_env():
    """Environment for the pure-Go jjv-api client: the signed-API keys. Loaded from the
    local config (~/.config/jjv/crypto.json); JJV_* env vars take precedence. Returns
    None when the keys are unavailable, so api_call falls back to the proprietary core."""
    req = os.environ.get("JJV_REQ_KEY")
    resp = os.environ.get("JJV_RESP_KEY")
    hdr = os.environ.get("JJV_CRYPTO_KEY_HDR")
    if not (req and resp and hdr) and CRYPTO.exists():
        try:
            c = json.loads(CRYPTO.read_text())
            req = req or c.get("req_key")
            resp = resp or c.get("resp_key")
            hdr = hdr or c.get("crypto_key_hdr")
        except Exception:
            pass
    if not (req and resp and hdr):
        return None
    e = dict(os.environ)
    e["JJV_REQ_KEY"], e["JJV_RESP_KEY"], e["JJV_CRYPTO_KEY_HDR"] = req, resp, hdr
    return e


def api_call(api_group, subpath, payload, timeout=30000):
    """Run one signed API call and return the decoded body dict.

    Prefers the pure-Go jjv-api client (cross-platform, no proprietary core; keys from
    ~/.config/jjv/crypto.json). Falls back to the Windows core daemon or the macOS
    jjv-core host when jjv-api is not set up.
    """
    if not APICONF.exists():
        die("no API config; run `jjv bootstrap`")
    d = device()
    env = {"apiGroup": api_group, "urlSubPath": subpath, "method": "POST",
           "timeout": timeout, "headers": {},
           "bodyContent": json.dumps(payload, separators=(",", ":"))}
    for f in ENVELOPE_FIELDS:
        if f in d:
            env[f] = d[f]

    cenv = crypto_env() if APIGW.exists() else None
    if cenv:  # pure-Go signed-API client: one-shot <apiconfig> <req>, same response shape
        req = STATE / "api.req.json"
        write_private(req, env)
        last = ""
        try:
            for attempt in range(3):  # the API hosts rotate; a single call can hit a dead one
                r = subprocess.run([str(APIGW), str(APICONF), str(req)],
                                   capture_output=True, text=True, timeout=60, env=cenv)
                if r.returncode == 0 and r.stdout.strip():
                    try:
                        return json.loads(json.loads(r.stdout)["response"]["bodyContent"])
                    except Exception:
                        last = "unparseable response"
                else:
                    last = (r.stderr or "no output").strip()[-300:]
                time.sleep(1)
        finally:
            req.unlink(missing_ok=True)
        die(f"API call to {subpath} failed after retries: {last}")

    if DAEMON:  # Windows core daemon: one HTTP call; same envelope, same response shape
        ensure_daemon()
        for attempt in range(3):
            try:
                data = daemon_call("api_service_call_api", env, timeout=timeout / 1000 + 30)
            except Exception as e:
                last = str(e)[-300:]
                time.sleep(1)
                continue
            if data.get("error"):
                last = data["error"]
                time.sleep(1)
                continue
            return json.loads(data["response"]["bodyContent"])
        die(f"API call to {subpath} failed after retries: {last}")

    if not COREGW.exists():
        die("no control-plane backend: build jjv-api (apicore/) and set "
            f"~/.config/jjv/crypto.json, or install jjv-core at {COREGW}")
    req = STATE / "api.req.json"
    write_private(req, env)
    last = ""
    try:
        for attempt in range(3):
            r = subprocess.run([str(COREGW), "api", str(APICONF), str(req)],
                               capture_output=True, text=True, timeout=60, env=core_env())
            if r.returncode == 0 and r.stdout.strip():
                try:
                    return json.loads(json.loads(r.stdout)["response"]["bodyContent"])
                except Exception:
                    last = "unparseable response"
            else:
                last = (r.stderr or "no output").strip()[-300:]
            time.sleep(1)
    finally:
        req.unlink(missing_ok=True)
    die(f"API call to {subpath} failed after retries: {last}")


def api_fail(body, what):
    return die(f"{what} failed ({body.get('errorCode')}): {body.get('errorMessage')}")


def save_session(uc):
    write_private(SESSION, {k: uc.get(k) for k in (
        "authorization", "token", "username", "accountId", "accountRole",
        "memberLevel", "serviceName", "serviceExpireTime")})


def require_session():
    if not SESSION.exists():
        die("not logged in; run `jjv login`")
    return json.loads(SESSION.read_text())


def refresh_auth():
    """Call /data for a fresh authorization token + geo; update the stored session."""
    s = require_session()
    b = api_call("xapi", "/api/v1.0/data", device_payload(authorization=s["authorization"]))
    if not b.get("success"):
        die(f"session refresh failed ({b.get('errorCode')}: {b.get('errorMessage')}); "
            "run `jjv login`")
    data = b["data"]
    save_session(data["userConfig"])
    groups = (data.get("groups", {}).get("normal") or {}).get("list", [])
    return data["userConfig"]["authorization"], data["userGeo"], data.get("appConfig", {}), groups


def list_groups():
    """The account's live groups (from /data), which match the current appServiceId.
    Falls back to the app's cached list when there is no usable session."""
    if SESSION.exists():
        try:
            live = refresh_auth()[3]
            if live:
                return live
        except SystemExit:
            pass
    return servers()


def extract_portable_outbound(core_node):
    """Pull the plain proxy outbound from a getNodesV2 xray node so it runs on the portable
    data plane (xray-jjv) with no masked core. None if the node isn't a plain xray proxy."""
    if core_node.get("coreType") != "xray":
        return None
    cc = core_node.get("coreConfig")
    cc = cc if isinstance(cc, dict) else json.loads(cc)
    env = core_node.get("coreRuntimeEnvVars", {})
    ptags = set(filter(None, env.get("XVPN_OUTBOUNDS_PROXY_TAGS", "").split(",")))
    cand = None
    for o in cc.get("outbounds", []):
        if o.get("protocol") in PROXY_PROTOCOLS:
            if o.get("tag") in ptags:
                return o
            cand = cand or o
    return cand


def cmd_login(a):
    user = a.user or input("email: ").strip()
    pw = a.password or getpass.getpass("password: ")
    body = device_payload(username=user, password=hashlib.md5(pw.encode()).hexdigest())
    b = api_call("xapi", "/api/v1.0/login", body)
    if not b.get("success"):
        api_fail(b, "login")
    uc = b["data"]["userConfig"]
    save_session(uc)
    print("logged in: {} ({}, {}; until {})".format(
        uc.get("username"), uc.get("accountRole"), uc.get("serviceName"),
        uc.get("serviceExpireTime", "?")))


def cmd_logout(_):
    SESSION.unlink(missing_ok=True)
    print("logged out")


def cmd_whoami(_):
    s = require_session()
    print("{} - {}, {} (until {})".format(
        s.get("username"), s.get("accountRole"), s.get("serviceName"),
        s.get("serviceExpireTime", "?")))


def _sh(*cmd):
    try:
        return subprocess.run(cmd, capture_output=True, text=True).stdout.strip()
    except Exception:
        return ""


def _timezone():
    off = -(time.altzone if (time.daylight and time.localtime().tm_isdst) else time.timezone) // 3600
    if os.path.islink("/etc/localtime"):
        tzid = os.readlink("/etc/localtime").split("zoneinfo/")[-1]
    else:
        try:
            import datetime
            tzid = datetime.datetime.now().astimezone().tzname() or time.tzname[0]
        except Exception:
            tzid = time.tzname[0] if time.tzname else "UTC"
    return "UTC{:+d}".format(off), tzid


def _region_lang():
    loc = os.environ.get("LC_ALL") or os.environ.get("LANG") or ""
    m = re.match(r"([A-Za-z]{2})(?:[_-]([A-Za-z]{2}))?", loc)
    lang = (m.group(1).lower() if m else "")
    region = (m.group(2).upper() if m and m.group(2) else "")
    if HOST_OS == "macos" and (not lang or not region):
        lang = lang or re.sub(r"[^a-z]", "", _sh("defaults", "read", "-g",
                              "AppleLanguages").lower().split('"')[-1].split("-")[0])[:2]
        region = region or (_sh("defaults", "read", "-g", "AppleLocale").split("_")[-1] or "US")[:2].upper()
    return (lang or "en"), (region or "US")


def _device_os():
    import platform as pf
    if HOST_OS == "macos":
        build = _sh("sw_vers", "-buildVersion")
        ver = _sh("sw_vers", "-productVersion") or pf.mac_ver()[0]
        return f"Version {ver} (Build {build})" if build else f"Version {ver}"
    if HOST_OS == "windows":
        return pf.platform()
    return f"{pf.system()} {pf.release()}"


def _device_model():
    import platform as pf
    if HOST_OS == "macos":
        return _sh("sysctl", "-n", "hw.model") or "Mac"
    return pf.node() or pf.machine() or HOST_OS


def build_device(prev=None):
    """Assemble a device identity from this machine + the installed app, using only the
    stdlib (no OS-specific shelling except macOS enrichment). The server identifies the
    device by `deviceId` (the app's own, already registered), not by the fingerprint, so
    the fingerprint is generated once and kept stable."""
    p = read_app_prefs()
    device_id = p.get("flutter.deviceId") or os.environ.get("JJV_DEVICE_ID")
    if not device_id and DAEMON:  # the Windows core manages its own device id
        ensure_daemon()
        device_id = daemon_device_id()
    if not device_id:
        die("no device id found; open the app once (or set JJV_DEVICE_ID), then retry")
    app_ver = p.get("flutter.appVersionNew")
    if not app_ver and HOST_OS == "macos":
        app_ver = int(re.sub(r"\D", "", _sh("/usr/bin/defaults", "read", APP_INFO,
                                            "CFBundleShortVersionString")) or 0)
    app_ver = int(app_ver or os.environ.get("JJV_APP_VER", 0))
    tz, tzid = _timezone()
    lang, region = _region_lang()
    keychain = (prev or {}).get("fingerprintRawDatas", {}).get("keychain") or os.urandom(16).hex()
    return {
        "productId": 10001, "platform": PLATFORM_TAG, "channel": CHANNEL_TAG,
        "appVer": app_ver, "lang": lang, "deviceId": device_id,
        "deviceModel": _device_model(), "deviceOs": _device_os(),
        "deviceInfoV2": {"countryCode": region, "languageCode": lang,
                         "timezone": tz, "timezoneCountry": tzid},
        "fingerprintRawDatas": {"keychain": keychain, "googleID": "", "gsfID": "",
                                "mediaID": "", "androidID": ""},
        "routerUserGeo": {}, "useOtherVpn": False,
    }


def cmd_bootstrap(_):
    """Generate jjv's device identity from this machine + the installed app, and capture
    the API endpoints. Self-contained: no data from any other machine is needed. Safe to
    re-run; it keeps a device.json's existing fingerprint."""
    p = read_app_prefs()
    raw = p.get("flutter.apiGroupConfig")
    if not raw:
        die("the app's API config is not available; open the app once, then retry")
    prev = json.loads(DEVICE.read_text()) if DEVICE.exists() else None
    dev = build_device(prev)
    write_private(DEVICE, dev)
    ag = json.loads(raw)
    ag["deviceId"] = dev["deviceId"]
    write_private(APICONF, ag)
    print(f"bootstrapped: device {dev['deviceModel']}, app v{dev['appVer']}, "
          f"API endpoints saved. Now run `jjv login`.")


def save_api_node(key, nodes):
    """Write jjv-core job files from getNodesV2 nodes. The requested SOCKS ports are
    already baked into each coreConfig, so no remapping is needed. skipMeasure: the
    connector builds channels from the config but the per-node measure URLs are
    unreachable from a censored network, so skip measurement and use the first node."""
    result = {"startId": int(time.time() * 1000), "timeout": 30000, "success": True,
              "skipMeasure": True,
              "nodes": [{"nodeId": n["nodeId"], "coreType": n["coreType"],
                         "coreConfig": n["coreConfig"],
                         "coreRuntimeEnvVars": n.get("coreRuntimeEnvVars", {}),
                         "timeout": 30000, "success": True} for n in nodes]}
    envtext = "\n".join(f"{k}={v}" for n in result["nodes"]
                        for k, v in n["coreRuntimeEnvVars"].items())
    NATIVE.mkdir(parents=True, exist_ok=True, mode=0o700)
    write_private(NATIVE / f"{key}.connopts.json", result)
    (NATIVE / f"{key}.env").write_text(envtext)
    os.chmod(NATIVE / f"{key}.env", 0o600)


def cmd_connect(a):
    """Fetch a server from the API (no app) and bring it up as the SOCKS proxy."""
    auth, geo, appcfg, groups = refresh_auth()
    g = {x["code"]: x for x in groups}.get(a.code) or {x["code"]: x for x in servers()}.get(a.code)
    if not g:
        die(f"no server '{a.code}'; see `jjv servers`")
    ru = {k: geo.get(k, "") for k in ("ip", "countryCode", "region", "location",
                                      "isp", "ispLabel", "accountKey", "deviceid", "appServiceId")}
    fetch = (appcfg.get("xvpnConfig", {}).get("proxyConnectorStartOptions", {})
             .get("routerApiFetchNodeCount") or 4)
    client = {"inboundsSocksPort": CORE_PORT, "inboundsDirectSocksPort": CORE_PORT + 1,
              "outboundsByedpiSocksPort": CORE_PORT + 2, "outboundsDnsttPorts": [],
              "logLevel": "warning", "platformOs": HOST_OS,
              "routingCountryCode": geo.get("countryCode", ""), "routingMode": "global",
              "sniffingDomainsExcluded": [], "supportSniffOverrideDestination": True}
    body = device_payload(authorization=auth, routerUserGeo=ru, groupParam=g["param"],
                          callID=f"jjv-{int(time.time() * 1000)}", fetchCount=fetch,
                          clientConfig=client)
    b = api_call("xrouter", "/api/v1.0/getNodesV2", body)
    if not b.get("success"):
        api_fail(b, "fetch nodes")
    allnodes = b["data"].get("nodes", [])
    name = g.get("name") or a.code
    key = slug(f"{name}-{g.get('code', '')}")
    # Prefer a portable node (a plain xray proxy that runs on xray-jjv, no core). Fall back
    # to the masked core only where the group serves nothing xray-native (e.g. sing-box).
    out = next((o for n in allnodes for o in (extract_portable_outbound(n),) if o), None)
    if out:
        out = json.loads(json.dumps(out))
        out["tag"] = "proxy"
        out.pop("mux", None)
        write_private(NODES / f"{key}.json",
                      {"name": key, "title": name, "country": g.get("country", ""),
                       "synced": int(time.time()), "outbound": out})
        kind = "portable"
    else:
        xnodes = [n for n in allnodes if n.get("coreType") == "xray"]
        if not xnodes:
            die("the group served no xray node (sing-box only); that needs the masked core")
        save_api_node(key, xnodes)
        write_private(NODES / f"{key}.json",
                      {"name": key, "title": name, "country": g.get("country", ""),
                       "synced": int(time.time()), "native": True,
                       "coreOutbound": {"tag": "proxy", "protocol": "socks",
                                        "settings": {"servers": [{"address": "127.0.0.1",
                                                                  "port": CORE_PORT}]}}})
        kind = "masked-core"
    s = settings()
    s["node"] = key
    write_private(SETTINGS, s)
    print(f"fetched: {name} ({g.get('country', '')}) [{kind}]")
    (cmd_restart if (running() or core_running()) else cmd_up)(a)


def last_connection():
    p = read_plist(GROUP_PLIST)
    return p.get("vpn_connect_id"), p.get("vpn_connect_finished.result")


def cmd_sync(a):
    if a.wait:
        before_id = last_connection()[0]
        open_app()
        print("pick a server and connect in the app; waiting", end="", flush=True)
        # A new connection gets a fresh connect-id (it carries a timestamp); the result
        # blob can be byte-identical when reconnecting to the same server, so don't wait on it.
        poll(lambda: last_connection()[0] not in (before_id, None), note=True)
    raw = last_connection()[1]
    if not raw:
        die("the app has no saved connection; connect once in the app, then retry")
    result = json.loads(raw)
    nodes = result.get("nodes", [])
    xray_nodes = [n for n in nodes if n.get("coreType") == "xray"]
    if not xray_nodes:
        kinds = ", ".join(sorted({n.get("coreType", "?") for n in nodes})) or "none"
        die(f"the app's last connection uses no xray node (cores: {kinds})")
    primary = xray_nodes[0]
    core = json.loads(primary["coreConfig"])
    outs = [o for o in core["outbounds"] if o["protocol"] in PROXY_PROTOCOLS]
    by_id = {g["id"]: g for g in servers()}
    attrs = (primary.get("channels") or [{}])[0].get("nodeAttrs", {})
    group = by_id.get(attrs.get("groupId"), {})
    name = group.get("name") or attrs.get("groupCode") or primary["nodeId"]
    key = slug(f"{name}-{group.get('code', '')}")
    node = {"name": key, "title": name, "country": group.get("country", ""),
            "synced": int(time.time()), "native": True,
            "coreOutbound": {"tag": "proxy", "protocol": "socks",
                             "settings": {"servers": [{"address": "127.0.0.1", "port": CORE_PORT}]}}}
    if outs:  # keep the raw proxy outbound too, so `jjv export` can emit links/sing-box
        node["outbound"] = outs[0]
    save_native(key, result)
    write_private(NODES / f"{key}.json", node)
    s = settings()
    s["node"] = key
    write_private(SETTINGS, s)
    print(f"saved: {key} (native: masked core)")
    if not outs:
        print("note: this node has no standard outbound, so `jjv export` is unavailable for it")
    if running() or core_running():
        print("run `jjv restart` to apply")
    if a.wait:
        print("you can disconnect in the app now")


def save_native(key, result):
    """Store the job files jjv-core needs: the connect options and the runtime env,
    with the core's SOCKS remapped to a fixed loopback port."""
    result = json.loads(json.dumps(result))  # deep copy
    result["skipMeasure"] = True
    env = dict(e.split("=", 1) for n in result["nodes"]
               for e in [f"{k}={v}" for k, v in n.get("coreRuntimeEnvVars", {}).items()])
    old_socks = env.get("XVPN_INBOUNDS_SOCKS_PORT")
    old_direct = env.get("XVPN_INBOUNDS_DIRECT_SOCKS_PORT")
    portmap = {}
    if old_socks:
        portmap[int(old_socks)] = CORE_PORT
    if old_direct:
        portmap[int(old_direct)] = CORE_PORT + 1
    for n in result["nodes"]:
        ev = n.get("coreRuntimeEnvVars", {})
        if old_socks:
            ev["XVPN_INBOUNDS_SOCKS_PORT"] = str(CORE_PORT)
        if old_direct:
            ev["XVPN_INBOUNDS_DIRECT_SOCKS_PORT"] = str(CORE_PORT + 1)
        cfg = json.loads(n["coreConfig"])
        for ib in cfg.get("inbounds", []):
            if ib.get("listen") in ("::1", "127.0.0.1", "localhost"):
                ib["listen"] = "127.0.0.1"
            if ib.get("port") in portmap:
                ib["port"] = portmap[ib["port"]]
        n["coreConfig"] = json.dumps(cfg)
    envtext = "\n".join(f"{k}={v}" for n in result["nodes"]
                        for k, v in n.get("coreRuntimeEnvVars", {}).items())
    NATIVE.mkdir(parents=True, exist_ok=True, mode=0o700)
    write_private(NATIVE / f"{key}.connopts.json", result)
    (NATIVE / f"{key}.env").write_text(envtext)
    os.chmod(NATIVE / f"{key}.env", 0o600)


def cmd_nodes(_):
    cur = settings()["node"]
    files = sorted(NODES.glob("*.json"))
    if not files:
        die("no saved nodes; run `jjv sync`")
    for f in files:
        n = json.loads(f.read_text())
        if n.get("outbound"):
            st = n["outbound"].get("streamSettings", {})
            desc = "{}+{}+{}".format(n["outbound"]["protocol"], st.get("network", "tcp"),
                                     st.get("security") or "no-tls")
        else:
            desc = "masked-core"
        print("{} {:<30} {:<18} {}synced {}".format(
            "*" if n["name"] == cur else " ", n["name"], desc,
            "[native] " if n.get("native") else "",
            time.strftime("%Y-%m-%d", time.localtime(n["synced"]))))


def cmd_use(a):
    s = settings()
    s["node"] = load_node(a.name)["name"]
    write_private(SETTINGS, s)
    print(f"selected: {s['node']}" + ("; run `jjv restart` to apply" if running() else ""))


def cmd_servers(a):
    q = (a.filter or "").lower()
    for g in list_groups():
        country = g.get("country", "")
        if q in f"{g.get('name','')} {country} {g.get('code','')}".lower():
            tier = "vip" if g.get("memberLevel") else "free"
            print("{:<16} {:<26} {:<20} {:<5} {}".format(
                g.get("code", ""), g.get("name", ""), country, tier, g.get("congestion", "")))


# ---------- routing ----------

def rule_kind(target):
    """Return ('ip'|'domain', xray matcher)."""
    if target.startswith("geoip:"):
        return "ip", target
    if target.startswith(("geosite:", "full:", "keyword:", "regexp:", "domain:")):
        return "domain", target
    try:
        ipaddress.ip_network(target, strict=False)
        return "ip", target
    except ValueError:
        pass
    d = target[2:] if target.startswith("*.") else target
    if not re.fullmatch(r"[\w-]+(\.[\w-]+)*", d):
        die(f"not a domain, IP range or geosite:/geoip: matcher: {target}")
    return "domain", "domain:" + d.lower()


def build(node, s):
    # Native nodes proxy into the masked core (jjv-core) over a local SOCKS hop;
    # other nodes use their own outbound directly.
    out = json.loads(json.dumps(node.get("coreOutbound") if node.get("native") else node["outbound"]))
    out["tag"] = "proxy"
    # The vendor's mux (h2mux / concurrency) is incompatible with upstream xray's mux and
    # silently stalls the tunnel; the portable data plane connects fine without it.
    out.pop("mux", None)
    rules, has_ip = [], False
    for r in s["rules"]:
        kind, m = rule_kind(r["target"])
        has_ip |= kind == "ip"
        if m.startswith("keyword:"):
            m = m[len("keyword:"):]
        rules.append({kind: [m], "outboundTag": r["action"]})
    rules.append({"ip": ["geoip:private"], "outboundTag": "direct"})
    # The first outbound is xray's default. A catch-all rule would match before IPs are resolved.
    outs = [out, {"tag": "direct", "protocol": "freedom"}, {"tag": "block", "protocol": "blackhole"}]
    outs.sort(key=lambda o: o["tag"] != s["default"])
    conf = {
        "log": {"loglevel": "warning"},
        "inbounds": [{
            "tag": "socks", "protocol": "socks", "listen": s["listen"], "port": s["port"],
            "settings": {"auth": "noauth", "udp": True},
            "sniffing": {"enabled": True, "routeOnly": True, "destOverride": ["http", "tls", "quic"]}}],
        "outbounds": outs,
        "routing": {"domainStrategy": "AsIs", "rules": rules}}
    if has_ip:
        # IP rules need hostnames resolved. Resolve through the tunnel, not local DNS.
        conf["routing"]["domainStrategy"] = "IPIfNonMatch"
        conf["dns"] = {"tag": "dns", "servers": ["https://1.1.1.1/dns-query", "https://8.8.8.8/dns-query", "tcp://8.8.8.8"]}
        rules.insert(0, {"inboundTag": ["dns"], "outboundTag": "proxy"})
    return conf


def xray(*args, **kw):
    # Stock xray for standard nodes. xray-jjv is a full xray superset, so where no
    # separate stock binary is installed (e.g. a core-less Linux/Windows box) it stands in.
    binpath = XRAY if XRAY.exists() else XRAY_CORE
    if not binpath.exists():
        die(f"xray is missing at {XRAY} (and no xray-jjv at {XRAY_CORE}); "
            "drop a binary in bin/ or set JJV_XRAY_CORE_BIN")
    assets = ASSETS if os.path.isdir(ASSETS) else str(CORE_ASSETS)
    env = dict(os.environ)
    env.setdefault("XRAY_LOCATION_ASSET", assets)
    return dict(args=[str(binpath), *args], env=env, **kw)


def check_conf(conf):
    path = STATE / "check.json"
    write_private(path, conf)
    try:
        p = subprocess.run(**xray("run", "-test", "-c", str(path)),
                           stdout=subprocess.PIPE, stderr=subprocess.STDOUT, universal_newlines=True)
    finally:
        path.unlink()
    if p.returncode:
        die("xray rejected the config:\n" + p.stdout.strip().splitlines()[-1])


def cmd_rule(a):
    s = settings()
    if a.op == "list":
        for r in s["rules"]:
            print(f"{r['action']:<7} {r['target']}")
        print(f"{s['default']:<7} (everything else)")
        return
    if a.op == "default":
        if a.args not in (["proxy"], ["direct"]):
            die("usage: jjv rule default proxy|direct")
        s["default"] = a.args[0]
    elif a.op == "clear":
        s["rules"] = []
    elif a.op == "rm":
        if not a.args:
            die("usage: jjv rule rm TARGET...")
        gone = set(a.args) - {r["target"] for r in s["rules"]}
        if gone:
            die("no such rule: " + ", ".join(sorted(gone)))
        s["rules"] = [r for r in s["rules"] if r["target"] not in a.args]
    else:
        if not a.args:
            die(f"usage: jjv rule {a.op} TARGET...")
        for t in a.args:
            rule_kind(t)
            s["rules"] = [r for r in s["rules"] if r["target"] != t]
            s["rules"].append({"action": a.op, "target": t})
    if s["node"] and XRAY.exists():
        check_conf(build(load_node(), s))
    write_private(SETTINGS, s)
    print("saved" + ("; run `jjv restart` to apply" if running() else ""))


# ---------- process ----------

def running():
    """PID of our xray, or None. Checks the command line so a reused PID is never touched."""
    return pid_of(PIDFILE, str(RUNCONF))


def pid_of(pidfile, needle):
    """PID in pidfile only if its command line still contains needle; else None."""
    try:
        pid = int(pidfile.read_text())
    except (FileNotFoundError, ValueError):
        return None
    cmd = subprocess.run(["ps", "-ww", "-o", "command=", "-p", str(pid)],
                         stdout=subprocess.PIPE, universal_newlines=True).stdout
    return pid if needle in cmd else None


def xray_dataplane():
    """True when the patched open-source xray should carry the tunnel instead of the
    proprietary masked core. Explicit via JJV_DATAPLANE=xray|core; otherwise auto: use it
    when it is present and no proprietary core is runnable on this host (e.g. Linux)."""
    want = os.environ.get("JJV_DATAPLANE", "").lower()
    if want in ("xray", "patched-xray"):
        return True
    if want == "core":
        return False
    return XRAY_CORE.exists() and not DAEMON and not COREGW.exists()


def core_running():
    if xray_dataplane():  # tunnel is up when patched xray serves the masked SOCKS on CORE_PORT
        return pid_of(XRAY_CORE_PID, "xray-jjv")
    if DAEMON:  # tunnel is up when the daemon serves the masked SOCKS on CORE_PORT
        return listening("127.0.0.1", CORE_PORT)
    return pid_of(CORE_PID, str(COREGW))


def start_core(node):
    """Bring up the masked tunnel for a native node and wait until its SOCKS is up."""
    if core_running():
        return
    if xray_dataplane():
        return start_xray_core(node)
    if DAEMON:
        name = node["name"]
        connopts = NATIVE / f"{name}.connopts.json"
        if not connopts.exists():
            die(f"no native data for '{name}'; run `jjv connect` first")
        ensure_daemon()
        # The daemon's proxy_connector_start takes the same options the macOS connector
        # does (startId, nodes[] with coreConfig/coreRuntimeEnvVars, skipMeasure); the
        # SOCKS ports are baked into each coreConfig, so it opens CORE_PORT itself.
        daemon_call("proxy_connector_start", json.loads(connopts.read_text()), timeout=60)
        for _ in range(100):
            if listening("127.0.0.1", CORE_PORT):
                return
            time.sleep(0.1)
        die(f"the masked core did not open its port; see {STATE / 'daemon.out'}")
    if not COREGW.exists():
        die(f"jjv-core is missing at {COREGW}")
    name = node["name"]
    connopts = NATIVE / f"{name}.connopts.json"
    envf = NATIVE / f"{name}.env"
    if not connopts.exists():
        die(f"no native data for '{name}'; run `jjv sync` while connected in the app")
    if listening("127.0.0.1", CORE_PORT):
        die(f"core port {CORE_PORT} is already in use")
    write_private(CORE_JOB, {"connopts": str(connopts), "env": str(envf),
                             "assets": str(CORE_ASSETS), "socksPort": CORE_PORT, "log": str(CORE_LOG)})
    with open(STATE / "core.out", "w") as out:
        os.chmod(STATE / "core.out", 0o600)
        p = subprocess.Popen([str(COREGW), str(CORE_JOB)], env=core_env(), stdin=subprocess.DEVNULL,
                             stdout=out, stderr=out, start_new_session=True)
    CORE_PID.write_text(str(p.pid))
    for _ in range(100):
        if p.poll() is not None:
            tail = (STATE / "core.out").read_text()[-600:]
            die(f"the masked core failed to start:\n{tail}\n"
                "the saved server may have expired; run `jjv sync --wait`")
        if listening("127.0.0.1", CORE_PORT):
            return
        time.sleep(0.1)
    p.terminate()
    die(f"the masked core did not open its port; see {STATE / 'core.out'}")


def start_xray_core(node):
    """Run the patched open-source xray on the node's coreConfig, serving masked SOCKS on
    CORE_PORT - a drop-in for the proprietary core. Uses the first channel of the saved
    connopts (the fork's core load-balances several; one is enough to carry traffic)."""
    name = node["name"]
    connopts = NATIVE / f"{name}.connopts.json"
    if not connopts.exists():
        die(f"no native data for '{name}'; run `jjv connect` first")
    if not XRAY_CORE.exists():
        die(f"patched xray not found at {XRAY_CORE}; build it with xray/build.sh "
            "(or set JJV_XRAY_CORE_BIN)")
    nodes = (json.loads(connopts.read_text()).get("nodes") or [])
    if not nodes:
        die(f"no channels in native data for '{name}'; run `jjv connect` again")
    cfg = json.loads(nodes[0]["coreConfig"])
    for r in cfg.get("routing", {}).get("rules", []):
        r.pop("ruleTag", None)  # the fork tolerates duplicate ruleTags; stock xray rejects them
    write_private(XRAY_CORE_CONF, cfg)
    if listening("127.0.0.1", CORE_PORT):
        die(f"core port {CORE_PORT} is already in use")
    env = dict(os.environ, XRAY_LOCATION_ASSET=str(CORE_ASSETS))
    with open(XRAY_CORE_LOG, "w") as out:
        os.chmod(XRAY_CORE_LOG, 0o600)
        p = subprocess.Popen([str(XRAY_CORE), "run", "-c", str(XRAY_CORE_CONF)], env=env,
                             stdin=subprocess.DEVNULL, stdout=out, stderr=out,
                             start_new_session=True)
    XRAY_CORE_PID.write_text(str(p.pid))
    for _ in range(100):
        if p.poll() is not None:
            die("the patched xray data plane exited:\n" + XRAY_CORE_LOG.read_text()[-600:]
                + "\nthe saved server may have expired; run `jjv connect` again")
        if listening("127.0.0.1", CORE_PORT):
            return
        time.sleep(0.1)
    p.terminate()
    die(f"the patched xray did not open its port; see {XRAY_CORE_LOG}")


def stop_core():
    if xray_dataplane():
        pid = pid_of(XRAY_CORE_PID, "xray-jjv")
        if pid:
            os.kill(pid, signal.SIGTERM)
            for _ in range(50):
                if not listening("127.0.0.1", CORE_PORT):
                    break
                time.sleep(0.1)
        XRAY_CORE_PID.unlink(missing_ok=True)
        return
    if DAEMON:
        if daemon_alive():
            try:
                daemon_call("proxy_connector_stop", {}, timeout=15)
            except Exception:
                pass
        stop_daemon()
        return
    pid = core_running()
    if not pid:
        return
    os.kill(pid, signal.SIGTERM)
    for _ in range(50):
        if not core_running():
            break
        time.sleep(0.1)
    CORE_PID.unlink(missing_ok=True)
    CORE_JOB.unlink(missing_ok=True)


def listening(host, port):
    host = {"0.0.0.0": "127.0.0.1", "::": "::1"}.get(host, host)
    try:
        socket.create_connection((host, port), 0.5).close()
        return True
    except OSError:
        return False


def cmd_up(a):
    if running():
        die("already running; use `jjv restart`")
    s = settings()
    if getattr(a, "port", None):
        s["port"] = a.port
    if getattr(a, "listen", None):
        s["listen"] = a.listen
    node = load_node()
    if listening(s["listen"], s["port"]):
        die(f"port {s['port']} is already in use; pick another with --port")
    if node.get("native"):
        start_core(node)
    conf = build(node, s)
    check_conf(conf)
    write_private(SETTINGS, s)
    write_private(RUNCONF, conf)
    with open(LOG, "w") as log:
        os.chmod(LOG, 0o600)
        p = subprocess.Popen(**xray("run", "-c", str(RUNCONF)), stdin=subprocess.DEVNULL,
                             stdout=log, stderr=log, start_new_session=True)
    PIDFILE.write_text(str(p.pid))
    for _ in range(50):
        if p.poll() is not None:
            die("xray exited:\n" + LOG.read_text()[-500:])
        if listening(s["listen"], s["port"]):
            break
        time.sleep(0.1)
    else:
        p.terminate()
        die(f"xray did not open the port; see {LOG}")
    if s["listen"] not in ("127.0.0.1", "::1", "localhost"):
        print("warning: this proxy has no password and is reachable from your network", file=sys.stderr)
    kind = ("patched xray" if xray_dataplane() else "masked core") if node.get("native") else "direct"
    print(f"up: {node['name']} ({kind}) on socks5h://{s['listen']}:{s['port']}")
    if not node.get("native"):
        srv = endpoint(node["outbound"])[1]
        try:
            socket.create_connection((srv["address"], srv["port"]), 5).close()
        except OSError:
            print("warning: the node is not reachable, it may have expired; get a new one with "
                  "`jjv sync --wait`", file=sys.stderr)


def cmd_down(_):
    pid = running()
    if not pid and not core_running():
        print("not running")
        return
    if pid:
        os.kill(pid, signal.SIGTERM)
        for _ in range(50):
            if not running():
                break
            time.sleep(0.1)
        else:
            die(f"xray (pid {pid}) did not stop")
        PIDFILE.unlink(missing_ok=True)
        RUNCONF.unlink(missing_ok=True)
    stop_core()
    print("down")


def cmd_restart(a):
    cmd_down(a)
    cmd_up(a)


def cmd_status(_):
    s, pid, cpid = settings(), running(), core_running()
    print(f"state:   {'up (pid %d)' % pid if pid else 'down'}")
    if cpid:
        print(f"core:    {'patched xray' if xray_dataplane() else 'masked core'} up (pid {cpid}) on 127.0.0.1:{CORE_PORT}")
    print(f"node:    {s['node'] or '-'}")
    print(f"socks5:  {s['listen']}:{s['port']}")
    print(f"routing: {len(s['rules'])} rule(s), everything else {s['default']}")


def trace(proxy=None):
    cmd = ["curl", "-sS", "-m", "20", "--noproxy", "*"]
    if proxy:
        cmd = ["curl", "-sS", "-m", "20", "-x", proxy]
    p = subprocess.run(cmd + ["https://www.cloudflare.com/cdn-cgi/trace"],
                       stdout=subprocess.PIPE, stderr=subprocess.PIPE, universal_newlines=True)
    f = dict(x.split("=", 1) for x in p.stdout.splitlines() if "=" in x)
    return (f"{f['ip']} ({f['loc']})", True) if "ip" in f else (f"failed: {p.stderr.strip()}", False)


def cmd_test(_):
    if not running():
        die("not running; start it with `jjv up`")
    c = json.loads(RUNCONF.read_text())["inbounds"][0]
    host = {"0.0.0.0": "127.0.0.1", "::": "[::1]", "::1": "[::1]"}.get(c["listen"], c["listen"])
    print("without proxy:", trace()[0])
    text, ok = trace(f"socks5h://{host}:{c['port']}")
    print("through proxy:", text)
    if not ok:
        sys.exit(1)


# ---------- export ----------

def endpoint(out):
    """Flatten an xray outbound to (protocol, server settings, user settings)."""
    st, proto = out["settings"], out["protocol"]
    if proto in ("vless", "vmess"):
        v = st["vnext"][0]
        return proto, v, v["users"][0]
    return proto, st["servers"][0], st["servers"][0]


def transport(out):
    st = out.get("streamSettings", {})
    net, sec = st.get("network", "tcp"), st.get("security") or "none"
    net = {"raw": "tcp", "websocket": "ws"}.get(net, net)
    if net not in ("tcp", "ws", "grpc", "httpupgrade"):
        die(f"export does not support the '{net}' transport; use `--format xray`")
    if sec not in ("none", "tls", "reality"):
        die(f"export does not support '{sec}' security; use `--format xray`")
    t = st.get(net + "Settings") or (st.get("rawSettings") if net == "tcp" else None) or {}
    if net == "tcp" and (t.get("header") or {}).get("type", "none") != "none":
        die("export does not support TCP header obfuscation; use `--format xray`")
    host = t.get("host") or (t.get("headers") or {}).get("Host") or ""
    return net, sec, t, host, st.get(sec + "Settings") or {}


def to_link(node):
    out = node["outbound"]
    proto, srv, user = endpoint(out)
    addr = f"[{srv['address']}]" if ":" in srv["address"] else srv["address"]
    tag = quote("JJ " + node["title"])
    net, sec, t, host, tls = transport(out)
    if proto == "shadowsocks":
        import base64
        cred = base64.urlsafe_b64encode(f"{user['method']}:{user['password']}".encode()).decode().rstrip("=")
        return f"ss://{cred}@{addr}:{srv['port']}#{tag}"
    if proto == "vmess":
        import base64
        v = {"v": "2", "ps": "JJ " + node["title"], "add": srv["address"], "port": str(srv["port"]),
             "id": user["id"], "aid": str(user.get("alterId", 0)), "scy": user.get("security", "auto"),
             "net": net, "type": "none", "host": host, "path": t.get("path") or t.get("serviceName", ""),
             "tls": "tls" if sec == "tls" else "", "sni": tls.get("serverName", "")}
        return "vmess://" + base64.b64encode(json.dumps(v).encode()).decode()
    q = {"type": net, "security": sec}
    if proto == "vless":
        q["encryption"] = user.get("encryption", "none")
        q["flow"] = user.get("flow", "")
    q.update(host=host, path=t.get("path", ""), serviceName=t.get("serviceName", ""),
             sni=tls.get("serverName", ""), fp=tls.get("fingerprint", ""),
             alpn=",".join(tls.get("alpn") or []), pbk=tls.get("publicKey") or tls.get("password", ""),
             sid=tls.get("shortId", ""))
    if tls.get("allowInsecure"):
        q["allowInsecure"] = "1"
    q = {k: v for k, v in q.items() if v}
    secret = user["id"] if proto == "vless" else user["password"]
    return f"{proto}://{quote(secret, safe='')}@{addr}:{srv['port']}?{urlencode(q, quote_via=quote)}#{tag}"


def to_singbox(node, s):
    out = node["outbound"]
    proto, srv, user = endpoint(out)
    net, sec, t, host, tls = transport(out)
    o = {"type": proto, "tag": "proxy", "server": srv["address"], "server_port": srv["port"]}
    if proto == "vless":
        if user.get("encryption", "none") != "none":
            die("sing-box does not support VLESS encryption; use `--format xray`")
        o.update(uuid=user["id"], packet_encoding="xudp")
        if user.get("flow"):
            o["flow"] = user["flow"]
    elif proto == "vmess":
        o.update(uuid=user["id"], security=user.get("security", "auto"),
                 alter_id=user.get("alterId", 0), packet_encoding="xudp")
    else:
        o["password"] = user["password"]
        if proto == "shadowsocks":
            o["method"] = user["method"]
    if net == "grpc":
        o["transport"] = {"type": "grpc", "service_name": t.get("serviceName", "")}
    elif net != "tcp":
        path = t.get("path") or "/"
        tr = o["transport"] = {"type": net}
        early = re.search(r"[?&]ed=(\d+)", path) if net == "ws" else None
        if early:
            path = re.sub(r"\?&?$", "", re.sub(r"(?<=[?&])ed=\d+&?", "", path)).rstrip("&")
            tr.update(max_early_data=int(early.group(1)), early_data_header_name="Sec-WebSocket-Protocol")
        tr["path"] = path
        if host:
            tr.update({"headers": {"Host": host}} if net == "ws" else {"host": host})
    if sec != "none":
        x = o["tls"] = {"enabled": True, "server_name": tls.get("serverName") or host or srv["address"]}
        if tls.get("alpn"):
            x["alpn"] = tls["alpn"]
        if tls.get("allowInsecure"):
            x["insecure"] = True
        if tls.get("fingerprint") or sec == "reality":
            x["utls"] = {"enabled": True, "fingerprint": tls.get("fingerprint") or "chrome"}
        if sec == "reality":
            x["reality"] = {"enabled": True, "public_key": tls.get("publicKey") or tls.get("password", ""),
                            "short_id": tls.get("shortId", "")}
    rules, skipped = [{"action": "sniff"}], []
    for r in s["rules"]:
        kind, m = rule_kind(r["target"])
        if m.startswith("geo"):
            skipped.append(m)
            continue
        key, val = "ip_cidr", m
        if kind == "domain":
            pre, val = m.split(":", 1)
            key = {"domain": "domain_suffix", "full": "domain",
                   "keyword": "domain_keyword", "regexp": "domain_regex"}[pre]
        act = {"action": "reject"} if r["action"] == "block" else {"outbound": r["action"]}
        rules.append(dict({key: [val]}, **act))
    if skipped:
        print("note: not carried into the sing-box config: " + ", ".join(skipped), file=sys.stderr)
    rules.append({"ip_is_private": True, "outbound": "direct"})
    return {
        "log": {"level": "warn"},
        "dns": {"servers": [{"type": "local", "tag": "local"}]},
        "inbounds": [{"type": "mixed", "tag": "in", "listen": s["listen"], "listen_port": s["port"]}],
        "outbounds": [o, {"type": "direct", "tag": "direct"}],
        "route": {"rules": rules, "final": s["default"], "default_domain_resolver": "local"}}


def _valid_device_id(text):
    return bool(re.fullmatch(r"[0-9a-fA-F]{16,64}", text or ""))


def _device_block_for(device_id):
    """A device identity block for an imported id on a machine without the app.
    Clones an existing device.json (keeping its enriched fields) and swaps the id,
    or falls back to a minimal block built from this machine + env tags."""
    if DEVICE.exists():
        dev = json.loads(DEVICE.read_text())
        dev["deviceId"] = device_id
        return dev
    tz, tzid = _timezone()
    lang, region = _region_lang()
    return {
        "productId": 10001, "platform": PLATFORM_TAG, "channel": CHANNEL_TAG,
        "appVer": int(os.environ.get("JJV_APP_VER", 0)), "lang": lang, "deviceId": device_id,
        "deviceModel": _device_model(), "deviceOs": _device_os(),
        "deviceInfoV2": {"countryCode": region, "languageCode": lang,
                         "timezone": tz, "timezoneCountry": tzid},
        "fingerprintRawDatas": {"keychain": os.urandom(16).hex(), "googleID": "",
                                "gsfID": "", "mediaID": "", "androidID": ""},
        "routerUserGeo": {}, "useOtherVpn": False,
    }


def _install_device(dev):
    """Persist a device identity block and keep apiconfig's deviceId in step."""
    if not dev.get("deviceId"):
        die("device block has no deviceId")
    write_private(DEVICE, dev)
    if APICONF.exists():
        ag = json.loads(APICONF.read_text())
        ag["deviceId"] = dev["deviceId"]
        write_private(APICONF, ag)


def cmd_device(a):
    """Show, export or import the portable device identity (the server keys your
    account to `deviceId`, so moving it lets another machine act as this device)."""
    if a.op == "show":
        if not DEVICE.exists():
            die("no device identity; run `jjv bootstrap` (with the app) or `jjv device import`")
        dev = json.loads(DEVICE.read_text())
        print(f"deviceId:   {dev['deviceId']}")
        print(f"platform:   {dev.get('platform')}  channel: {dev.get('channel')}  appVer: {dev.get('appVer')}")
        print(f"model/os:   {dev.get('deviceModel')} / {dev.get('deviceOs')}")
        return
    if a.op == "export":
        if not DEVICE.exists():
            die("no device identity to export; run `jjv bootstrap` first")
        text = DEVICE.read_text()
        if a.target:
            path = Path(a.target)
            if path.exists():
                die(f"{path} already exists")
            write_private(path, json.loads(text))
            print(f"wrote {path} (device identity; keep it private)")
        else:
            print(text if text.endswith("\n") else text + "\n", end="")
        return
    # import
    if not a.target:
        die("usage: jjv device import <file.json | DEVICE_ID>")
    src = a.target
    if _valid_device_id(src):
        dev = _device_block_for(src.lower())
    else:
        path = Path(src)
        if not path.exists():
            die(f"not a device file or a device id: {src}")
        try:
            dev = json.loads(path.read_text())
        except json.JSONDecodeError:
            die(f"{path} is not valid JSON")
        if "deviceId" not in dev and _valid_device_id(dev.get("id", "")):
            dev = _device_block_for(dev["id"])
    _install_device(dev)
    print(f"imported device {dev['deviceId']}")


def cmd_bundle(a):
    """Move a whole working setup to another machine. `export` packs the device
    identity, session and all saved nodes into one file; `import` installs them so
    the tunnel runs on any machine via the native data plane (xray-jjv), no core needed."""
    if a.op == "export":
        if not DEVICE.exists():
            die("nothing to export; run `jjv bootstrap` and `jjv login` first")
        nodes = [json.loads(f.read_text()) for f in sorted(NODES.glob("*.json"))]
        tunnel_only = getattr(a, "tunnel_only", False)
        bundle = {
            "jjvBundle": 1,
            "created": int(time.time()),
            "device": json.loads(DEVICE.read_text()),
            "session": None if tunnel_only else (json.loads(SESSION.read_text()) if SESSION.exists() else None),
            "apiconfig": None if tunnel_only else (json.loads(APICONF.read_text()) if APICONF.exists() else None),
            "nodes": nodes,
            "settings": {k: settings().get(k) for k in ("node", "listen", "port")},
        }
        runnable = sum(1 for n in nodes if n.get("outbound"))
        if not a.target:
            print(json.dumps(bundle, indent=2, ensure_ascii=False))
            return
        path = Path(a.target)
        if path.exists():
            die(f"{path} already exists")
        write_private(path, bundle)
        print(f"wrote {path}: device + {len(nodes)} node(s) ({runnable} runnable without a core)"
              + (", session" if bundle["session"] else "") + ".")
        print("Keep it private: it carries node credentials"
              + ("" if tunnel_only else " and your account session token") + ". "
              + "Install elsewhere with `jjv bundle import`.")
        return
    # import
    if not a.target:
        die("usage: jjv bundle import <file.json>")
    path = Path(a.target)
    if not path.exists():
        die(f"no such file: {path}")
    try:
        b = json.loads(path.read_text())
    except json.JSONDecodeError:
        die(f"{path} is not valid JSON")
    if not b.get("jjvBundle"):
        die("not a jjv bundle (missing jjvBundle marker)")
    if b.get("device"):
        _install_device(b["device"])
    if b.get("apiconfig"):
        write_private(APICONF, b["apiconfig"])
    if b.get("session"):
        write_private(SESSION, b["session"])
    nodes = b.get("nodes") or []
    for n in nodes:
        write_private(NODES / f"{slug(n['name'])}.json", n)
    s = settings()
    want = (b.get("settings") or {}).get("node")
    runnable = [n for n in nodes if n.get("outbound")]
    runnable_names = {n["name"] for n in runnable}
    has_core = COREGW.exists() or DAEMON
    if want and (NODES / f"{slug(want)}.json").exists() and (want in runnable_names or has_core):
        s["node"] = want
    elif runnable:
        s["node"] = runnable[0]["name"]   # prefer a node that runs without a core
    elif want and (NODES / f"{slug(want)}.json").exists():
        s["node"] = want
    for k in ("listen", "port"):
        if (b.get("settings") or {}).get(k) is not None:
            s[k] = b["settings"][k]
    write_private(SETTINGS, s)
    print(f"imported: device {b['device']['deviceId'] if b.get('device') else '(none)'}, "
          f"{len(nodes)} node(s) ({len(runnable)} runnable without a core).")
    print(f"selected '{s.get('node')}'. Start the tunnel with `jjv up`." if s.get("node")
          else "No node selected; pick one with `jjv use <name>`, then `jjv up`.")


def cmd_export(a):
    node, s = load_node(a.name), settings()
    if a.format in ("link", "sing-box") and not node.get("outbound"):
        die(f"'{node['name']}' is a masked (finalmask) node; its obfuscation is not expressible "
            "as a standard link or sing-box config. Use it with `jjv up` (native mode).")
    if a.format == "link":
        text = to_link(node)
    else:
        conf = to_singbox(node, s) if a.format == "sing-box" else build(node, s)
        text = json.dumps(conf, indent=2, ensure_ascii=False)
    if a.output:
        path = Path(a.output)
        if path.exists():
            die(f"{path} already exists")
        with os.fdopen(os.open(str(path), os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o600), "w") as f:
            f.write(text + "\n")
        print(f"wrote {path} (contains your credentials)")
    else:
        print(text)


def main():
    p = argparse.ArgumentParser(prog="jjv", description=__doc__,
                                formatter_class=argparse.RawDescriptionHelpFormatter)
    sub = p.add_subparsers(dest="cmd", metavar="command")
    sub.required = True

    def add(name, fn, help_):
        c = sub.add_parser(name, help=help_, description=help_)
        c.set_defaults(fn=fn)
        return c

    c = add("login", cmd_login, "log in to your JumpJump account (no app needed)")
    c.add_argument("-u", "--user", help="account email (prompted if omitted)")
    c.add_argument("--password", help="password (prompted securely if omitted)")
    add("logout", cmd_logout, "forget the stored session")
    add("whoami", cmd_whoami, "show the logged-in account")
    add("bootstrap", cmd_bootstrap, "capture API endpoints + device id from the app")
    c = add("connect", cmd_connect, "fetch a server by code and bring it up (no app)")
    c.add_argument("code", help="server code, from `jjv servers`")
    c.add_argument("-p", "--port", type=int, help="SOCKS port (remembered; default 1080)")
    c.add_argument("--listen", help="listen address (remembered; default 127.0.0.1)")
    add("sync", cmd_sync, "save the node from the app's last connection").add_argument(
        "-w", "--wait", action="store_true", help="open the app and wait for a new connection")
    add("nodes", cmd_nodes, "list saved nodes")
    add("use", cmd_use, "select a saved node").add_argument("name")
    add("servers", cmd_servers, "list the servers your account offers").add_argument("filter", nargs="?")
    for n, f, h in (("up", cmd_up, "start the SOCKS5 proxy"), ("restart", cmd_restart, "restart the proxy")):
        c = add(n, f, h)
        c.add_argument("-p", "--port", type=int, help="SOCKS port (remembered; default 1080)")
        c.add_argument("--listen", help="listen address (remembered; default 127.0.0.1)")
    add("down", cmd_down, "stop the proxy")
    add("status", cmd_status, "show current state")
    add("test", cmd_test, "compare your IP with and without the proxy")
    c = add("rule", cmd_rule, "split routing: first matching rule wins")
    c.add_argument("op", choices=("list",) + ACTIONS + ("rm", "clear", "default"))
    c.add_argument("args", nargs="*", metavar="TARGET",
                   help="example.com, 10.0.0.0/8, geosite:netflix, geoip:ir, full:, keyword:, regexp:")
    c = add("export", cmd_export, "export a node for other clients (contains credentials)")
    c.add_argument("name", nargs="?")
    c.add_argument("-f", "--format", choices=("link", "sing-box", "xray"), default="link")
    c.add_argument("-o", "--output")
    c = add("device", cmd_device, "show / export / import the portable device identity")
    c.add_argument("op", choices=("show", "export", "import"))
    c.add_argument("target", nargs="?", metavar="FILE|DEVICE_ID",
                   help="for import: a device json file or a bare device id; for export: output file")
    c = add("bundle", cmd_bundle, "move device + session + nodes to another machine in one file")
    c.add_argument("op", choices=("export", "import"))
    c.add_argument("target", nargs="?", metavar="FILE", help="bundle file (stdout if omitted on export)")
    c.add_argument("--tunnel-only", action="store_true",
                   help="export: omit the account session token and API config (data plane only)")
    a = p.parse_args()
    a.fn(a)


if __name__ == "__main__":
    main()
