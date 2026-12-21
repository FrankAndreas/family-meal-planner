"""The contract check's API session (scripts/contract-check.sh starts the family hub, the stand-in for the internet and both
backends, then runs this, a mode at a time):

  internet   runs until it is stopped, in a container of the check: the stand-in for the internet (a recipe site, the
             Swissmilk pages and photos, Bring!, the AI's service and Cloudflare Access's keys). Every request is written
             down with the address it came from, so each backend's requests can be told apart
  session    sets up invented people in the fresh hub, runs the same session against each backend and compares the
             answers, then the databases, the files and the requests to the internet; then keeps what `swapped` needs
  swapped    each backend runs on the other's data: everything is read again and must be, to the byte, what the data's
             author answered; then the same changes are made to both and compared again, with the databases
  wire       Bring! and the AI as they are in production (not the fakes): their HTTP clients talk to the stand-in
  bare       no mail secret, no AI, no Bring! login: the refusals of a backend that is switched off
  no-hub     the hub is stopped; then checks that all modes together met every route and every refusal code
  load       (for scripts/measure-memory.sh) people for the hub, and the big requests
  hub        (for scripts/measure-memory.sh) only the hub's people

Compared are the status, all headers but IGNORED_HEADERS and the body (JSON by its values: 0 is not False and 1 not 1.0).
Between the two backends, ids stay as they are (both run the same steps, so they must be the same), times are reduced to
their shape, photo names are numbered in the order they appear, and pictures are compared by type, size (+-1 px), the colours
of their corners and that no metadata is left. A 422 is compared by its status and its list of `loc` and `type`, never by
its wording. Each answer that differs on purpose is in ALLOWED, with exactly those two answers; one that no longer differs
fails the check. The databases are compared table by table, row by row, with times by their format and the hour,
secrets by their form. Run by the repository's venv (Pillow makes the pictures), from a folder of its own: --state.
Nothing here reads backend/data; all people and recipes are invented.
"""

import argparse
import os
import base64
import hashlib
import http.client
import http.server
import io
import json
import re
import socket
import sqlite3
import ssl
import subprocess
import sys
import threading
import time
import urllib.error
import urllib.parse
import urllib.request
import uuid
from collections import Counter
from collections.abc import Callable
from dataclasses import dataclass
from datetime import date, datetime, timedelta, timezone
from email.message import EmailMessage
from pathlib import Path

from PIL import Image

try:
    import pillow_heif

    pillow_heif.register_heif_opener()
except ImportError:  # the stand-in in the Python image has it; the check itself needs it
    pass

DIFFERENT = 3  # the exit status when answers differ; 1 is Python's for a crash
ROOT = Path(__file__).resolve().parent.parent
ADMIN_PIN = "1111"
PIN = "2468"
HUB_HEADERS = {"X-Requested-With": "hub"}
CSRF = {"X-Requested-With": "meals"}
OUTSIDE_IP = {"Cf-Connecting-Ip": "203.0.113.7"}
OUTSIDE = " outside"
TEAM = "team.example.org"
AUDIENCE = "a" * 64
SECRET = "contract-inbound-secret"
# Parents: Pat, Sam and Noa (no access); children: Kim, Lou and Rolf (who leaves the hub during the session).
# Pat and Kim also come from outside, through the (stand-in) Cloudflare Access, and have confirmed addresses
PEOPLE = {"Pat": "PARENT", "Kim": "CHILD", "Sam": "PARENT", "Lou": "CHILD", "Rolf": "CHILD", "Noa": "PARENT"}
FROM_OUTSIDE = ("Pat", "Kim")
READERS = ("Pat", "Sam", "Kim", "Lou", "Pat" + OUTSIDE, "Kim" + OUTSIDE)

IGNORED_HEADERS = {"date", "server", "connection", "transfer-encoding", "keep-alive"}
TIME = re.compile(r"^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d(\.\d+)?$")
PHOTO_NAME = re.compile(r"[0-9a-f]{32}\.jpg")
STORED_TIME = re.compile(r"^\d{4}-\d\d-\d\d \d\d:\d\d:\d\d\.\d{6}$")
NOTHING = object()


# --- requests ----------------------------------------------------------------------------------------------------


class NoRedirect(urllib.request.HTTPRedirectHandler):
    def redirect_request(self, *args, **kwargs):
        return None


OPENER = urllib.request.build_opener(urllib.request.ProxyHandler({}), NoRedirect())


def request(method, url, body=None, headers=None, content_type="application/json", timeout=120):
    """(status, headers, body bytes); never raises on an HTTP status. A server that answers before it has read a big body
    (413) and hangs up is heard too."""
    data = None
    headers = dict(headers or {})
    if body is not None:
        data = body if isinstance(body, bytes) else json.dumps(body).encode()
        headers["Content-Type"] = content_type
    parts = urllib.parse.urlsplit(url)
    connection = http.client.HTTPConnection(parts.hostname, parts.port, timeout=timeout)
    try:
        connection.putrequest(method, parts.path + (f"?{parts.query}" if parts.query else ""), skip_accept_encoding=True)
        for name, value in headers.items():
            connection.putheader(name, value)
        if data is not None or method in ("POST", "PUT", "PATCH"):
            connection.putheader("Content-Length", str(len(data or b"")))
        connection.endheaders()
        if data:
            try:
                connection.sock.sendall(data)
            except (BrokenPipeError, ConnectionResetError):
                pass
        try:
            response = connection.getresponse()
        except (http.client.RemoteDisconnected, ConnectionResetError, http.client.BadStatusLine):
            # The server hung up without an answer (a panic): status 0, so the check goes on and the step differs
            return 0, http.client.HTTPMessage(), b""
        return response.status, response.msg, response.read()
    finally:
        connection.close()


def multipart(fields, files=(), field="file"):
    """The body of a form and its content type; files: (name, bytes, type) each."""
    boundary = uuid.uuid4().hex
    parts = []
    for name, data, mime in files:
        parts.append(
            f'--{boundary}\r\nContent-Disposition: form-data; name="{field}"; filename="{name}"\r\n'
            f"Content-Type: {mime}\r\n\r\n".encode() + data + b"\r\n"
        )
    for name, value in fields.items():
        parts.append(f'--{boundary}\r\nContent-Disposition: form-data; name="{name}"\r\n\r\n{value}\r\n'.encode())
    parts.append(f"--{boundary}--\r\n".encode())
    return b"".join(parts), f"multipart/form-data; boundary={boundary}"


# --- pictures ----------------------------------------------------------------------------------------------------

CORNERS = ((200, 30, 30), (30, 160, 60), (30, 60, 200), (220, 200, 40))


def picture(width, height, file_format="JPEG", **save):
    """An invented picture: four areas of one colour each, so a turned or wrongly coloured one is noticed."""
    image = Image.new("RGB", (width, height))
    for i, colour in enumerate(CORNERS):
        x, y = (i % 2) * (width // 2), (i // 2) * (height // 2)
        image.paste(colour, (x, y, width if i % 2 else width // 2, height if i // 2 else height // 2))
    out = io.BytesIO()
    image.save(out, file_format, **save)
    return out.getvalue()


def rotated_jpeg(width, height):
    """A phone's photo: stored lying, its EXIF says to turn it (and where it was taken)."""
    exif = Image.Exif()
    exif[0x0112] = 6
    exif[0x010F] = "Camera Muster"
    return picture(width, height, "JPEG", exif=exif)


def cmyk_jpeg(width, height):
    out = io.BytesIO()
    Image.open(io.BytesIO(picture(width, height))).convert("CMYK").save(out, "JPEG")
    return out.getvalue()


def look_of(data):
    """What is compared of a picture: its format, size, corner colours and that no metadata is left."""
    with Image.open(io.BytesIO(data)) as image:
        w, h = image.size
        rgb = image.convert("RGB")
        spots = ((w // 8, h // 8), (w - 1 - w // 8, h // 8), (w // 8, h - 1 - h // 8), (w - 1 - w // 8, h - 1 - h // 8))
        return {
            "format": image.format, "size": [w, h], "corners": [list(rgb.getpixel(spot)) for spot in spots],
            "metadata": bool(image.getexif()),
        }


def a_mail(from_addr="pat@example.org", subject="Rezept", text="Schau mal", message_id=None, html=None, images=(), links=()):
    """A mail as a phone sends it when sharing: text, maybe HTML, and pictures attached."""
    message = EmailMessage()
    message["From"] = f"Pat <{from_addr}>"
    message["To"] = "rezepte@example.ch"
    message["Subject"] = subject
    message["Date"] = "Thu, 29 Oct 2026 20:15:00 +0100"
    message["Message-ID"] = message_id or f"<{uuid.uuid4().hex}@example.org>"
    message.set_content(text + "".join(f"\n{link}" for link in links))
    if html:
        message.add_alternative(html, subtype="html")
    for name, data in images:
        message.add_attachment(data, maintype="image", subtype="png", filename=name)
    return message.as_bytes()


# --- the stand-in for the internet -----------------------------------------------------------------------------

PAGES = ROOT / "tests" / "pages"
JSONLD = """<!doctype html><html><head><title>Kürbissuppe</title>
<script type="application/ld+json">{"@context":"https://schema.org","@type":"Recipe","name":"Kürbissuppe",
"recipeYield":"4 Portionen","prepTime":"PT15M","cookTime":"PT30M","inLanguage":"de",
"recipeIngredient":["1 Kürbis","2 Zwiebeln","1 l Bouillon","Salz"],
"recipeInstructions":[{"@type":"HowToStep","text":"Kürbis würfeln."},{"@type":"HowToStep","text":"Köcheln."}],
"keywords":"Suppe, Herbst","image":"http://recipes.example.org/pic.jpg"}</script></head><body></body></html>"""
OG_PAGE = """<!doctype html><html><head><meta property="og:image" content="/pic.jpg"></head><body>x</body></html>"""
TEXT_PAGE = """<!doctype html><html><head><title>Omas Kuchen</title></head><body><h1>Omas Kuchen</h1>
<p>200 g Mehl, 3 Eier, 100 g Zucker. Alles mischen und 40 Minuten backen.</p></body></html>"""


def internet(state, tls_port, plain_port):
    """The stand-in for the internet; stops only when killed."""
    jwks = (state / "cf-jwks.json").read_bytes()
    log_lock = threading.Lock()
    pic = picture(1000, 700)
    swissmilk_pic = picture(64, 48)
    search = (PAGES / "swissmilk-search.html").read_bytes()
    recipe = (PAGES / "swissmilk-recipe.html").read_bytes()

    class Handler(http.server.BaseHTTPRequestHandler):
        protocol_version = "HTTP/1.1"

        def log_message(self, *args):
            pass

        def note(self, body=b""):
            entry = {
                "client": self.client_address[0], "method": self.command, "host": self.headers.get("Host", "").split(":")[0],
                "path": self.path, "headers": {k.lower(): v for k, v in self.headers.items()}, "body": body.decode("utf-8", "replace"),
            }
            with log_lock, (state / "internet.jsonl").open("a") as file:
                file.write(json.dumps(entry) + "\n")

        def send(self, status, data=b"", kind="text/html; charset=utf-8", headers=()):
            self.send_response(status)
            self.send_header("Content-Type", kind)
            self.send_header("Content-Length", str(len(data)))
            for name, value in headers:
                self.send_header(name, value)
            self.end_headers()
            self.wfile.write(data)

        def do_GET(self):
            self.note()
            host, path = self.headers.get("Host", "").split(":")[0], self.path
            if host == TEAM and path == "/cdn-cgi/access/certs":
                return self.send(200, jwks, "application/json")
            if host == "www.swissmilk.ch":
                if path.startswith("/de/suche/"):
                    return self.send(500, b"broken") if "unerreichbar" in path.lower() else self.send(200, search)
                if path.startswith("/de/rezepte-kochideen/rezepte/LM_moved/"):
                    return self.send(302, headers=[("Location", "https://www.swissmilk.ch/de/rezepte-kochideen/rezepte/LM_div_0812_03/kartoffelgratin/")])
                if path.startswith("/de/rezepte-kochideen/rezepte/LM_away/"):
                    return self.send(302, headers=[("Location", "http://recipes.example.org/jsonld")])
                if path.startswith("/de/rezepte-kochideen/rezepte/LM_gone/"):
                    return self.send(404, b"gone")
                if path.startswith("/de/rezepte-kochideen/rezepte/"):
                    return self.send(200, recipe)
                return self.send(404, b"no")
            if host == "api.swissmilk.ch":
                return self.send(200, swissmilk_pic, "image/jpeg")
            if host == "recipes.example.org":
                big = b"<p>" + b"x" * (4 * 1024 * 1024) + b"</p>"
                pages = {
                    "/jsonld": (200, JSONLD.encode()), "/blog": (200, (PAGES / "blog-plain.html").read_bytes()),
                    "/like": (200, (PAGES / "swissmilk-like.html").read_bytes()),
                    "/none": (200, (PAGES / "no-recipe.html").read_bytes()), "/text": (200, TEXT_PAGE.encode()),
                    "/og": (200, OG_PAGE.encode()), "/big": (200, big), "/gone": (404, b"gone"),
                    "/almost": (200, b"<p>" + b"x" * (3 * 1024 * 1024 - 8) + b"</p>"),
                }
                if path in pages:
                    return self.send(*pages[path])
                if path == "/pic.jpg":
                    return self.send(200, pic, "image/jpeg")
                if path == "/pic.png":
                    return self.send(200, picture(300, 200, "PNG"), "image/png")
                if path == "/broken.jpg":
                    return self.send(200, b"no picture", "image/jpeg")
                if path == "/pdf":
                    return self.send(200, b"%PDF-1.4", "application/pdf")
                if path == "/redirect":
                    return self.send(302, headers=[("Location", "/jsonld")])
                if path == "/redirect-private":
                    return self.send(302, headers=[("Location", "http://10.0.0.5/secret")])
                if path == "/redirect-name":
                    return self.send(301, headers=[("Location", "http://intern.example.org/x")])
                if path == "/loop":
                    return self.send(302, headers=[("Location", "/loop")])
                if path == "/slow":
                    time.sleep(12)
                    return self.send(200, JSONLD.encode())
                return self.send(404, b"no")
            self.send(404, b"unknown")

        def do_POST(self):
            body = self.rfile.read(int(self.headers.get("Content-Length") or 0))
            self.note(body)
            host, path = self.headers.get("Host", "").split(":")[0], self.path
            if host == "api.getbring.com" and path == "/rest/v2/bringauth":
                form = urllib.parse.parse_qs(body.decode())
                email = (form.get("email") or [""])[0]
                if form.get("password") == ["wrong"]:
                    return self.send(401, b"{}", "application/json")
                if email.startswith("down@"):
                    return self.send(500, b"{}", "application/json")
                short = email.startswith(("short@", "revoked@"))
                return self.send(200, json.dumps({
                    "uuid": "wire-user", "publicUuid": "wire-public", "access_token": "wire-access", "token_type": "Bearer",
                    "refresh_token": "wire-revoked" if email.startswith("revoked@") else "wire-refresh", "expires_in": 10 if short else 3600}).encode(), "application/json")
            if host == "api.getbring.com" and path == "/rest/v2/bringauth/token":
                if "wire-revoked" in body.decode():
                    return self.send(401, b"{}", "application/json")
                return self.send(200, json.dumps({"access_token": "wire-renewed", "token_type": "Bearer", "expires_in": 3600}).encode(), "application/json")
            if host == "api.infomaniak.com":
                text = body.decode()
                if "SERVER" in text:
                    return self.send(500, b"{}", "application/json")
                if "KAPUTT" in text:
                    return self.send(200, json.dumps({"choices": [{"message": {"content": "this is not json"}}], "usage": {"total_tokens": 5}}).encode(), "application/json")
                question = json.loads(text)["messages"][0]["content"]
                first = next((p.get("text", "") for p in question if p.get("type") == "text"), "") if isinstance(question, list) else str(question)
                if "TRANSLATE:" in first:
                    data = json.loads(first.split("TRANSLATE:", 1)[1])
                    data["title"] = "EN " + data["title"]
                    answer = data
                elif "RECIPES:" in first:
                    answer = {str(r["id"]): ["main", "pizza"] for r in json.loads(first.split("RECIPES:", 1)[1])} | {"999999": ["main"]}
                else:
                    answer = {
                        "title": "Wire-Risotto", "servings": 4, "servings_unit": None, "prep_minutes": 5, "cook_minutes": 20,
                        "ingredients": [{"amount": 300, "unit": "g", "name": "Reis", "note": ""}], "steps": ["Kochen."],
                        "tags": [], "categories": ["main"], "uncertain": [], "image_index": 0, "language": "de"}
                return self.send(200, json.dumps({"choices": [{"message": {"content": json.dumps(answer)}}], "usage": {"total_tokens": 77}}).encode(), "application/json")
            self.send(404, b"no")

        def do_PUT(self):
            body = self.rfile.read(int(self.headers.get("Content-Length") or 0))
            self.note(body)
            if self.headers.get("Host", "").split(":")[0] == "api.getbring.com":
                if "wire-work" in self.path:
                    return self.send(404, b"{}", "application/json")
                if b"FAIL" in body:
                    return self.send(500, b"{}", "application/json")
                return self.send(204)
            self.send(404, b"no")

    class Plain(Handler):
        pass

    def bring_lists(handler_class):
        original = handler_class.do_GET

        def do_GET(self):
            if self.headers.get("Host", "").split(":")[0] == "api.getbring.com" and self.path.endswith("/lists"):
                self.note()
                return self.send(200, json.dumps({"lists": [{"listUuid": "wire-home", "name": "Zuhause"}, {"listUuid": "wire-work", "name": "Büro"}]}).encode(), "application/json")
            return original(self)

        handler_class.do_GET = do_GET

    bring_lists(Handler)
    context = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
    context.load_cert_chain(state / "ca.pem", state / "tls-key.pem")
    secure = http.server.ThreadingHTTPServer(("0.0.0.0", tls_port), Handler)
    secure.socket = context.wrap_socket(secure.socket, server_side=True)
    insecure = http.server.ThreadingHTTPServer(("0.0.0.0", plain_port), Handler)
    threading.Thread(target=secure.serve_forever, daemon=True).start()
    insecure.serve_forever()


def asked(state):
    path = state / "internet.jsonl"
    return [json.loads(line) for line in path.read_text().splitlines()] if path.exists() else []


# --- Cloudflare Access (made with openssl: no packages needed) ----------------------------------------------------


def b64(data):
    return base64.urlsafe_b64encode(data).rstrip(b"=").decode()


def openssl(*args, data=None):
    return subprocess.run(["openssl", *args], input=data, capture_output=True, check=True).stdout


def make_access(state, emails):
    """A key of Cloudflare's stand-in, its public key as the keys Cloudflare publishes, and a login for each address."""
    key = state / "cf-key.pem"
    openssl("genrsa", "-out", str(key), "2048")
    modulus = int(openssl("rsa", "-in", str(key), "-noout", "-modulus").decode().strip().split("=")[1], 16)
    n = b64(modulus.to_bytes((modulus.bit_length() + 7) // 8, "big"))
    (state / "cf-jwks.json").write_text(json.dumps({"keys": [{"kty": "RSA", "kid": "contract", "alg": "RS256", "use": "sig", "n": n, "e": "AQAB"}], "public_certs": []}))
    tokens = {}
    for email in emails:
        header = b64(json.dumps({"alg": "RS256", "kid": "contract", "typ": "JWT"}).encode())
        claims = b64(json.dumps({"email": email, "aud": [AUDIENCE], "iss": f"https://{TEAM}", "iat": int(time.time()) - 5, "exp": int(time.time()) + 3600}).encode())
        signature = openssl("dgst", "-sha256", "-sign", str(key), data=f"{header}.{claims}".encode())
        tokens[email] = f"{header}.{claims}.{b64(signature)}"
    return tokens


# --- the hub: people and their logins --------------------------------------------------------------------------


class Hub:
    def __init__(self, url, state):
        self.url, self.state = url, state

    def login(self, name, pin=PIN):
        """The person's hub_session token and the cookies the hub needs for changes."""
        status, headers, body = request("POST", f"{self.url}/api/login", {"name": name, "pin": pin}, HUB_HEADERS)
        if status != 200:
            sys.exit(f"hub login of {name}: {status} {body[:200]!r}")
        cookies = [c.split(";")[0] for c in headers.get_all("Set-Cookie") or []]
        session = next(c for c in cookies if c.startswith("hub_session="))
        return session.split("=", 1)[1], "; ".join(c for c in cookies if c.startswith(("hub_session=", "hub_manage=")))

    def as_admin(self, method, path, body=None):
        _, cookies = self.login("Admin", ADMIN_PIN)
        status, _, answer = request(method, f"{self.url}{path}", body, {**HUB_HEADERS, "Cookie": cookies})
        if status >= 300:
            sys.exit(f"hub {method} {path}: {status} {answer[:200]!r}")
        return json.loads(answer) if answer else None

    def set_up(self, people=PEOPLE, share=True):
        """The people and the planner's tile (key "meals"); returns everyone's tokens ("Pat", "Pat outside", ...)."""
        self.ids = {
            name: self.as_admin("POST", "/api/people", {
                "name": name, "pin": PIN, "role": role,
                "email": f"{name.lower()}@example.org" if name in FROM_OUTSIDE else None,
            })["id"]
            for name, role in people.items()
        }
        self.tile = self.as_admin("POST", "/api/tiles", {
            "name": "Essen", "local_url": "http://localhost", "app_key": "meals", "people": self.with_access(),
        })["id"]
        # An address counts once its mailed link was opened
        wanted = [name for name in FROM_OUTSIDE if name in people]
        self.wait_for_mails(len(wanted))
        for line in (self.state / "outbox.jsonl").read_text().splitlines():
            token = re.search(r"confirm-email#token=([^\s]+)", json.loads(line)["text"]).group(1)
            status, _, answer = request("POST", f"{self.url}/api/email-confirm", {"token": token}, HUB_HEADERS)
            if status >= 300:
                sys.exit(f"hub email-confirm: {status} {answer[:200]!r}")
        # The planner's tile shares the confirmed addresses: recipe mails come from them
        if share:
            self.as_admin("PATCH", f"/api/tiles/{self.tile}", {"share_email": True})
        return {name: self.login(name)[0] for name in people}

    def wait_for_mails(self, count):
        outbox = self.state / "outbox.jsonl"
        for _ in range(100):
            if outbox.exists() and len(outbox.read_text().splitlines()) >= count:
                return
            time.sleep(0.1)
        sys.exit("the hub's mails did not arrive")

    def with_access(self):
        return [i for name, i in self.ids.items() if name != "Noa"]

    def give_access(self, people):
        self.as_admin("PATCH", f"/api/tiles/{self.tile}", {"people": people})


# --- the session -------------------------------------------------------------------------------------------------


class Session:
    """One backend's run: every answer recorded under its step's name."""

    def __init__(self, base, tokens):
        self.base, self.tokens = base, tokens
        self.records = []
        self.names = Counter()
        self.later, self.replaying = [], False

    def run_later(self):
        self.replaying = True
        for args in self.later:
            self.call(*args)
        self.replaying = False

    def call(self, step, who, method, path, body=None, headers=None, content_type="application/json"):
        if step in COERCED and not self.replaying:
            # Python coerces these (text for a number, 4.0 for a whole number) and keeps the change, Go refuses: they would
            # change the data from here on, so they run after everything else
            self.later.append((step, who, method, path, body, headers, content_type))
            return None
        sent = {}
        if who and who.endswith(OUTSIDE):
            sent = OUTSIDE_IP | {"Cf-Access-Jwt-Assertion": self.tokens[who]} | CSRF
        elif who:
            sent = {"Authorization": f"Bearer {self.tokens[who]}"}
        status, answer_headers, answer = request(
            method, self.base + urllib.parse.quote(path, safe="/?&=%:+,@~;-_.!*'()[]#$"), body, sent | (headers or {}), content_type
        )
        if os.environ.get("SHOW") and re.search(os.environ["SHOW"], step):
            print(f"  [{self.base[-5:]}] {step}: {status} {answer[:160]!r}", flush=True)
        self.names[step] += 1
        if self.names[step] > 1:
            step = f"{step} #{self.names[step]}"
        record = {
            "step": step, "method": method, "path": urllib.parse.urlsplit(path).path, "status": status,
            "headers": {k.lower(): v for k, v in answer_headers.items() if k.lower() not in IGNORED_HEADERS},
            "sha256": hashlib.sha256(answer).hexdigest(), "size": len(answer),
            # Nothing in it that must differ between two runs: its bytes can be compared, not only its values
            "plain": not (re.search(rb"\d{4}-\d\d-\d\d[T ]\d\d:\d\d", answer) or PHOTO_NAME.search(answer.decode("latin-1"))),
        }
        kind = answer_headers.get("Content-Type") or ""
        if kind.startswith("image/") and status == 200 and answer:
            try:
                record["picture"] = look_of(answer)
            except Exception:
                record["picture"] = {"unreadable": True}
        elif kind.startswith("application/json") and answer:
            record["body"] = json.loads(answer)
            # JSON may be written with other spaces: its content is compared, the bytes apart (see `bytes_differ`)
            record["headers"].pop("content-length", None)
        else:
            record["body"] = answer.decode("latin-1")
        if status == 422:
            # For the check that a 422 does not repeat what was sent: the body and the query's values
            sent_body = body if isinstance(body, (bytes, str)) else json.dumps(body) if body is not None else ""
            if isinstance(sent_body, bytes):
                sent_body = sent_body.decode("utf-8", "replace")
            record["sent"] = sent_body + " " + " ".join('"' + urllib.parse.unquote(v) + '"' for v in re.findall(r"=([^&]*)", urllib.parse.urlsplit(path).query))
            record["answer"] = answer.decode("utf-8", "replace")
        self.records.append(record)
        return record.get("body")

    def status_of(self, step):
        return next(r["status"] for r in reversed(self.records) if r["step"] == step or r["step"].startswith(step + " #"))

    def wait_item(self, step, who, item, timeout=60):
        """The item once it isn't processing any more (the importer runs in a thread of its own)."""
        if not isinstance(item, dict) or "id" not in item:
            return None
        end = time.time() + timeout
        while True:
            answer = self.call(f"{step}: poll", who, "GET", f"/api/inbox/{item['id']}")
            self.records.pop()  # how long it took isn't compared
            self.names[f"{step}: poll"] -= 1
            if not isinstance(answer, dict) or answer.get("status") != "processing" or time.time() > end:
                return self.call(f"{step}: result", who, "GET", f"/api/inbox/{item['id']}")
            time.sleep(0.2)


ABSENT = 999999


def part_recipes(base, tokens):
    s = Session(base, tokens)
    today = date.today()
    monday = today - timedelta(days=today.weekday())

    def day(offset):
        return (today + timedelta(days=offset)).isoformat()

    def week(offset=0):
        return (monday + timedelta(days=7 * offset)).isoformat()

    cookie = {"Cookie": f"hub_session={tokens['Pat']}"}

    # --- who is asking
    s.call("health", None, "GET", "/health")
    s.call("config", None, "GET", "/api/config")
    s.call("config outside", None, "GET", "/api/config", headers=OUTSIDE_IP)
    s.call("hub", None, "GET", "/api/hub")
    s.call("hub outside", None, "GET", "/api/hub", headers=OUTSIDE_IP)
    s.call("no such route", None, "GET", "/nope")
    s.call("no such api route", "Pat", "GET", "/api/nope")
    s.call("wrong method", "Pat", "DELETE", "/api/me")
    s.call("wrong method 2", "Pat", "POST", "/api/recipes/1/favorite")
    s.call("no login", None, "GET", "/api/me")
    s.call("bad login", None, "GET", "/api/me", headers={"Authorization": "Bearer not-a-hub-token"})
    s.call("basic auth", None, "GET", "/api/me", headers={"Authorization": "Basic abc"})
    s.call("empty bearer", None, "GET", "/api/me", headers={"Authorization": "Bearer  "})
    s.call("lowercase bearer", None, "GET", "/api/me", headers={"Authorization": f"bearer {tokens['Pat']}"})
    s.call("no access", "Noa", "GET", "/api/me")
    s.call("no login outside", None, "GET", "/api/me", headers=OUTSIDE_IP)
    s.call("home cookie outside", None, "GET", "/api/me", headers=OUTSIDE_IP | {"Cookie": f"hub_session={tokens['Pat']}"})
    s.call("bearer outside", None, "GET", "/api/me", headers=OUTSIDE_IP | {"Authorization": f"Bearer {tokens['Pat']}"})
    s.call("bad assertion outside", None, "GET", "/api/me", headers=OUTSIDE_IP | {"Cf-Access-Jwt-Assertion": "x.y.z"})
    s.call("stranger outside", "Stranger" + OUTSIDE, "GET", "/api/me")
    s.call("assertion at home", None, "GET", "/api/me", headers={"Cf-Access-Jwt-Assertion": tokens["Pat" + OUTSIDE]})
    s.call("cookie login", None, "GET", "/api/me", headers=cookie)
    for who in READERS:
        s.call(f"me {who}", who, "GET", "/api/me")
    s.call("users as child", "Kim", "GET", "/api/users")
    s.call("users outside as child", "Kim" + OUTSIDE, "GET", "/api/users")
    users = s.call("users", "Pat", "GET", "/api/users")
    ids = {u["name"]: u["id"] for u in users}
    s.call("users outside", "Pat" + OUTSIDE, "GET", "/api/users")
    s.call("removed users, none", "Pat", "GET", "/api/users/removed")
    s.call("removed users as child", "Lou", "GET", "/api/users/removed")
    s.call("csrf, cookie at home", None, "POST", "/api/recipes", {"title": "x", "servings": 1}, headers=cookie)
    s.call("csrf, cookie at home with header", None, "POST", "/api/recipes", {"title": "Mit Cookie", "servings": 1}, headers=cookie | CSRF)
    s.call("csrf, wrong value", None, "POST", "/api/recipes", {"title": "x", "servings": 1}, headers=cookie | {"X-Requested-With": "inventory"})
    s.call("csrf outside", "Pat" + OUTSIDE, "POST", "/api/recipes", {"title": "x", "servings": 1}, headers={"X-Requested-With": "x"})
    s.call("csrf outside, no header", "Pat" + OUTSIDE, "DELETE", "/api/bring", headers={"X-Requested-With": ""})
    s.call("csrf before the body", None, "POST", "/api/recipes", b"{not json", headers=cookie)
    s.call("login before the body", None, "POST", "/api/recipes", b"{not json")
    s.call("no access before the body", "Noa", "POST", "/api/recipes", {})
    s.call("child before the body", "Kim", "PATCH", "/api/settings", {"family_size": 0})
    s.call("parents only", "Lou", "DELETE", "/api/recipes/1")
    s.call("csrf, safe method", None, "GET", "/api/units", headers=cookie)
    s.call("delete user, parent only", "Lou", "DELETE", f"/api/users/{ids['Kim']}")
    s.call("delete user, unknown", "Pat", "DELETE", f"/api/users/{ABSENT}")
    s.call("delete user, still in the hub", "Pat", "DELETE", f"/api/users/{ids['Kim']}")
    s.call("delete user, text id", "Pat", "DELETE", "/api/users/abc")

    # --- settings
    s.call("settings", "Lou", "GET", "/api/settings")
    s.call("settings, no login", None, "GET", "/api/settings")
    for step, sent in (
        ("family size", {"family_size": 5}), ("week start", {"week_start": 0}), ("empty", {}),
        ("staples", {"staples": ["Salz", " Pfeffer ", "salz", "Öl", "ÖL"]}), ("all", {"family_size": 4, "week_start": 0, "staples": ["Salz", "Wasser"]}),
        ("nulls", {"family_size": None, "week_start": None, "staples": None}),
        ("zero size", {"family_size": 0}), ("21 size", {"family_size": 21}), ("20 size", {"family_size": 20}), ("4 again", {"family_size": 4}),
        ("size as text", {"family_size": "4"}), ("size as float", {"family_size": 4.0}), ("size as 4.5", {"family_size": 4.5}),
        ("size as bool", {"family_size": True}), ("size as big", {"family_size": 10 ** 30}),
        ("week start 7", {"week_start": 7}), ("week start -1", {"week_start": -1}),
        ("blank staple", {"staples": ["Salz", " "]}), ("51 staples", {"staples": [f"s{i}" for i in range(51)]}),
        ("long staple", {"staples": ["x" * 41]}), ("40 staple", {"staples": ["x" * 40, "ä" * 40]}), ("staples as text", {"staples": "Salz"}),
        ("unknown key", {"language": "de"}), ("list as body", [1]), ("text as body", "x"),
    ):
        s.call(f"settings patch: {step}", "Pat", "PATCH", "/api/settings", sent)
    s.call("settings patch: no JSON", "Pat", "PATCH", "/api/settings", b"{not json")
    s.call("settings patch: no body", "Pat", "PATCH", "/api/settings")
    s.call("settings patch: wrong content type", "Pat", "PATCH", "/api/settings", b'{"family_size": 3}', content_type="text/plain")
    s.call("settings patch: child", "Kim", "PATCH", "/api/settings", {"family_size": 3})
    s.call("settings patch: outside", "Pat" + OUTSIDE, "PATCH", "/api/settings", {"week_start": 0})
    s.call("settings after", "Sam", "GET", "/api/settings")

    # --- recipes
    full = {
        "title": "  Älplermagronen  ", "servings": 4, "servings_unit": "Personen", "prep_minutes": 20, "cook_minutes": 40,
        "ingredients": [
            {"group": " Teig ", "amount": 400, "unit": "g", "name": " Makkaroni ", "note": " ohne Ei "},
            {"amount": 300, "unit": "g", "name": "Kartoffeln", "note": "festkochend"},
            {"amount": 2.5, "unit": "dl", "name": "Rahm"}, {"amount": 2, "unit": "piece", "name": "Zwiebeln"},
            {"amount": None, "unit": None, "name": "Salz", "group": ""}, {"amount": 0.333, "unit": "l", "name": "Bouillon"},
        ],
        "steps": ["  Kochen.  ", "", "   ", "Mischen."], "tags": ["Pasta", "pasta", " Käse "], "categories": ["main", "main", "side"],
        "notes": "Mit Apfelmus <lecker> & \"gut\"\n", "source_url": "https://example.org/älpler", "language": "de",
    }
    r1 = s.call("recipe create full", "Pat", "POST", "/api/recipes", full)
    r2 = s.call("recipe create: Blech", "Kim", "POST", "/api/recipes", {
        "title": "Apfelwähe", "servings": 1, "servings_unit": "Blech", "tags": ["Dessert", "Pasta"], "categories": ["baking", "dessert"],
        "ingredients": [{"amount": 1, "name": "Kuchenteig"}, {"amount": 4, "unit": "piece", "name": "Äpfel"}, {"amount": 100, "unit": "g", "name": "Zucker"}],
        "steps": ["Teig auslegen.", "Äpfel darauf."], "source_url": "Betty Bossi, S. 42"})
    r3 = s.call("recipe create: soup", "Sam", "POST", "/api/recipes", {
        "title": "gemüsesuppe", "servings": 6.5, "prep_minutes": 0, "cook_minutes": 30, "tags": ["Suppe", "vegi"], "categories": ["soup"],
        "ingredients": [{"amount": 3, "unit": "piece", "name": "Rüebli"}, {"amount": 1, "unit": "bunch", "name": "Petersilie"}, {"amount": 1, "unit": "l", "name": "Bouillon"}]})
    r4 = s.call("recipe create minimal", "Lou", "POST", "/api/recipes", {"title": "Toast", "servings": 2})
    r5 = s.call("recipe create: breakfast", "Pat" + OUTSIDE, "POST", "/api/recipes", {
        "title": "Birchermüesli", "servings": 2, "categories": ["breakfast"], "language": "en", "source_kind": "scan",
        "ingredients": [{"amount": 100, "unit": "g", "name": "Haferflocken"}, {"amount": 2, "unit": "piece", "name": "Äpfel"}]})
    r6 = s.call("recipe create: with a link", "Pat", "POST", "/api/recipes", {"title": "Spaghetti", "servings": 4, "source_url": "http://example.org/spaghetti", "tags": ["Pasta"], "categories": ["main"],
                                                                         "ingredients": [{"amount": 500, "unit": "g", "name": "Spaghetti"}, {"amount": 1, "unit": "can", "name": "Tomaten", "note": "gehackt"}]})
    r7 = s.call("recipe create: rolf's", "Rolf", "POST", "/api/recipes", {"title": "Rolfs Pizza", "servings": 2, "categories": ["main"], "ingredients": [{"amount": 1, "unit": "pack", "name": "Pizzateig"}]})
    for step, sent in (
        ("no title", {"servings": 1}), ("empty title", {"title": "  ", "servings": 1}), ("null title", {"title": None, "servings": 1}),
        ("long title", {"title": "x" * 201, "servings": 1}), ("200 title", {"title": "ü" * 200, "servings": 1}), ("no servings", {"title": "x"}),
        ("servings 0", {"title": "x", "servings": 0}), ("servings 100", {"title": "x", "servings": 100}), ("servings 100.1", {"title": "x", "servings": 100.1}),
        ("servings text", {"title": "x", "servings": "4"}), ("servings null", {"title": "x", "servings": None}), ("servings nan", {"title": "x", "servings": "NaN"}),
        ("servings unit long", {"title": "x", "servings": 1, "servings_unit": "x" * 31}), ("servings unit people", {"title": "x", "servings": 1, "servings_unit": "Portionen."}),
        ("minutes 1441", {"title": "x", "servings": 1, "prep_minutes": 1441}), ("minutes -1", {"title": "x", "servings": 1, "cook_minutes": -1}),
        ("minutes 1.5", {"title": "x", "servings": 1, "cook_minutes": 1.5}), ("minutes 5.0", {"title": "x", "servings": 1, "cook_minutes": 5.0}),
        ("ingredient no name", {"title": "x", "servings": 1, "ingredients": [{"amount": 1}]}),
        ("ingredient blank name", {"title": "x", "servings": 1, "ingredients": [{"name": " "}]}),
        ("ingredient amount 0", {"title": "x", "servings": 1, "ingredients": [{"name": "a", "amount": 0}]}),
        ("ingredient amount -1", {"title": "x", "servings": 1, "ingredients": [{"name": "a", "amount": -1}]}),
        ("ingredient unit", {"title": "x", "servings": 1, "ingredients": [{"name": "a", "unit": "kg2"}]}),
        ("ingredient unit null", {"title": "x", "servings": 1, "ingredients": [{"name": "a", "unit": None}]}),
        ("ingredient note long", {"title": "x", "servings": 1, "ingredients": [{"name": "a", "note": "x" * 201}]}),
        ("ingredient name long", {"title": "x", "servings": 1, "ingredients": [{"name": "x" * 201}]}),
        ("ingredient group long", {"title": "x", "servings": 1, "ingredients": [{"name": "a", "group": "x" * 101}]}),
        ("201 ingredients", {"title": "x", "servings": 1, "ingredients": [{"name": "a"}] * 201}),
        ("101 steps", {"title": "x", "servings": 1, "steps": ["a"] * 101}), ("steps null", {"title": "x", "servings": 1, "steps": None}),
        ("step as number", {"title": "x", "servings": 1, "steps": [1]}),
        ("21 tags", {"title": "x", "servings": 1, "tags": [f"t{i}" for i in range(21)]}), ("long tag", {"title": "x", "servings": 1, "tags": ["x" * 41]}),
        ("21 categories", {"title": "x", "servings": 1, "categories": ["main"] * 21}), ("bad category", {"title": "x", "servings": 1, "categories": ["pizza"]}),
        ("notes long", {"title": "x", "servings": 1, "notes": "x" * 10001}), ("notes 10000", {"title": "x", "servings": 1, "notes": "ü" * 10000}),
        ("source kind", {"title": "x", "servings": 1, "source_kind": "fax"}), ("source url file", {"title": "x", "servings": 1, "source_url": "file:///etc/passwd"}),
        ("source url javascript", {"title": "x", "servings": 1, "source_url": "javascript:alert(1)"}), ("source url long", {"title": "x", "servings": 1, "source_url": "http://x/" + "a" * 1000}),
        ("source url text with a colon", {"title": "x", "servings": 1, "source_url": "Seite 4: Salat"}), ("source url blank", {"title": "x", "servings": 1, "source_url": "   "}),
        ("language", {"title": "x", "servings": 1, "language": "fr"}), ("inbox item missing", {"title": "x", "servings": 1, "inbox_item_id": ABSENT}),
        ("unknown key", {"title": "x", "servings": 1, "rating": 5}), ("list", []), ("number", 3),
    ):
        s.call(f"recipe create refused: {step}", "Pat", "POST", "/api/recipes", sent)
    s.call("recipe create refused: no JSON", "Pat", "POST", "/api/recipes", b"{not json")
    s.call("recipe create refused: no body", "Pat", "POST", "/api/recipes")
    s.call("recipe create refused: bad UTF-8", "Pat", "POST", "/api/recipes", b'{"title": "\xff", "servings": 1}')
    s.call("recipe create refused: duplicate key", "Pat", "POST", "/api/recipes", b'{"title": "a", "title": "b", "servings": 1}')
    s.call("recipe create refused: NaN", "Pat", "POST", "/api/recipes", b'{"title": "a", "servings": NaN}')
    s.call("recipe create refused: huge number", "Pat", "POST", "/api/recipes", b'{"title": "a", "servings": 1e999}')
    s.call("recipe create: form", "Pat", "POST", "/api/recipes", b"title=x&servings=1", content_type="application/x-www-form-urlencoded")
    s.call("recipe create: JSON with a charset", "Pat", "POST", "/api/recipes", {"title": "Mit Charset", "servings": 1}, content_type="application/json; charset=utf-8")
    s.call("recipe create: text/plain JSON", "Pat", "POST", "/api/recipes", b'{"title": "x", "servings": 1}', content_type="text/plain")
    s.call("recipe create: 1 + 1 ingredients", "Pat", "POST", "/api/recipes", {"title": "Dup", "servings": 1.0, "ingredients": [{"name": "a", "amount": 1.0}, {"name": "A", "amount": 2}]})
    s.call("recipe create: 4.0 servings", "Pat", "POST", "/api/recipes", {"title": "Vier", "servings": 4.0, "prep_minutes": 5})
    s.call("recipe create: tag spelling", "Sam", "POST", "/api/recipes", {"title": "Tagtest", "servings": 1, "tags": ["PASTA", "pasta", "Vegi", "vegi", "ÄPFEL"]})
    s.call("recipe create: tag in the family's spelling", "Sam", "POST", "/api/recipes", {"title": "Tagtest 2", "servings": 1, "tags": ["käse", "KÄSE", "suppe"]})
    s.call("recipe create: long and unicode", "Sam", "POST", "/api/recipes", {"title": "Ünïcödé 😀 Rezept", "servings": 1, "notes": "😀 \u2028 \u0000 end", "steps": ["😀"], "tags": ["😀"]})
    s.call("recipe create: many ingredients", "Sam", "POST", "/api/recipes", {"title": "Viele", "servings": 3, "ingredients": [{"name": f"Zutat {i}", "amount": i + 0.5, "unit": "g"} for i in range(200)]})
    s.call("recipes", "Pat", "GET", "/api/recipes")
    s.call("recipes outside", "Kim" + OUTSIDE, "GET", "/api/recipes")
    for step, query in (
        ("q", "q=magronen"), ("q accents", "q=alpler"), ("q upper", "q=SUPPE"), ("q ingredient", "q=Rüebli"), ("q empty", "q="), ("q space", "q=%20"),
        ("q like", "q=%25"), ("q underscore", "q=_"), ("tag", "tag=Pasta"), ("tag lower", "tag=pasta"), ("tag none", "tag=Nichts"),
        ("category", "category=main"), ("category none", "category=none"), ("category empty", "category="), ("category bad", "category=pizza"),
        ("favorites mine", "favorites=mine"), ("favorites any", "favorites=any"), ("favorites bad", "favorites=all"),
        ("q + tag + category", "q=a&tag=Pasta&category=main"), ("double q", "q=a&q=b"), ("unknown param", "x=1"),
    ):
        s.call(f"recipes: {step}", "Pat", "GET", f"/api/recipes?{query}")
    s.call("tags", "Lou", "GET", "/api/tags")
    s.call("units", "Lou", "GET", "/api/units")
    s.call("units, no login", None, "GET", "/api/units")
    s.call("recipe read", "Lou", "GET", f"/api/recipes/{r1['id']}")
    for step, query in (
        ("people 2", "people=2"), ("people 6", "people=6"), ("people 0.5", "people=0.5"), ("people 100", "people=100"), ("people 0", "people=0"),
        ("people 101", "people=101"), ("people text", "people=abc"), ("people empty", "people="), ("people 1e1", "people=1e1"), ("people nan", "people=nan"),
        ("people 3.333", "people=3.333"), ("people inf", "people=inf"), ("people neg", "people=-2"), ("people twice", "people=2&people=3"),
    ):
        s.call(f"recipe read: {step}", "Pat", "GET", f"/api/recipes/{r1['id']}?{query}")
    for who, recipe in (("Blech 1", r2), ("Blech 3", r2), ("soup", r3)):
        for people in (1, 2, 7.5, 12):
            s.call(f"recipe read {who}: people {people}", "Sam", "GET", f"/api/recipes/{recipe['id']}?people={people}")
    s.call("recipe read: unknown", "Pat", "GET", f"/api/recipes/{ABSENT}")
    s.call("recipe read: zero", "Pat", "GET", "/api/recipes/0")
    s.call("recipe read: negative", "Pat", "GET", "/api/recipes/-1")
    s.call("recipe read: text", "Pat", "GET", "/api/recipes/abc")
    s.call("recipe read: huge", "Pat", "GET", "/api/recipes/99999999999999999999")
    s.call("recipe read: leading zero", "Pat", "GET", f"/api/recipes/0{r1['id']}")
    s.call("recipe read: plus", "Pat", "GET", f"/api/recipes/+{r1['id']}")
    s.call("recipe read: trailing slash", "Pat", "GET", f"/api/recipes/{r1['id']}/")
    s.call("recipes: trailing slash", "Pat", "GET", "/api/recipes/")
    s.call("recipe update", "Kim", "PUT", f"/api/recipes/{r2['id']}", {**full, "title": "Apfelwähe neu", "servings": 2, "tags": ["Pasta", "Wähe"], "ingredients": [{"amount": 2, "name": "Teig", "unit": "pack"}], "language": None, "categories": ["dessert"]})
    s.call("recipe update: tag order", "Sam", "PUT", f"/api/recipes/{r3['id']}", {"title": "Gemüsesuppe", "servings": 6.5, "tags": ["vegi", "Suppe"], "categories": ["soup", "starter"], "ingredients": [{"amount": 3, "unit": "piece", "name": "Rüebli"}]})
    s.call("recipe update: unknown", "Pat", "PUT", f"/api/recipes/{ABSENT}", {"title": "x", "servings": 1})
    s.call("recipe update: invalid", "Pat", "PUT", f"/api/recipes/{r1['id']}", {"title": "", "servings": 1})
    s.call("recipe update: no source kind change", "Pat", "PUT", f"/api/recipes/{r6['id']}", {"title": "Spaghetti", "servings": 4, "source_kind": "text", "source_url": None, "tags": [], "categories": ["main"]})
    s.call("recipe update: outside", "Pat" + OUTSIDE, "PUT", f"/api/recipes/{r4['id']}", {"title": "Toast", "servings": 2, "notes": "knusprig"})
    s.call("recipe update: no login", None, "PUT", f"/api/recipes/{r4['id']}", {"title": "Toast", "servings": 2})
    for who, recipe, stars in (("Pat", r1, 5), ("Sam", r1, 3), ("Kim", r1, 4), ("Pat", r3, 2), ("Lou", r3, 5), ("Kim", r2, 1), ("Pat", r2, 4), ("Rolf", r7, 5)):
        s.call(f"rate {recipe['id']} by {who}", who, "PUT", f"/api/recipes/{recipe['id']}/rating", {"stars": stars})
    s.call("rate again", "Pat", "PUT", f"/api/recipes/{r1['id']}/rating", {"stars": 2})
    s.call("rate remove", "Sam", "PUT", f"/api/recipes/{r1['id']}/rating", {"stars": None})
    s.call("rate remove, none there", "Sam", "PUT", f"/api/recipes/{r1['id']}/rating", {"stars": None})
    for step, sent in (("0", {"stars": 0}), ("6", {"stars": 6}), ("text", {"stars": "3"}), ("float", {"stars": 3.5}), ("3.0", {"stars": 3.0}), ("missing", {}), ("true", {"stars": True}), ("unknown", {"stars": 3, "x": 1})):
        s.call(f"rate refused: {step}", "Pat", "PUT", f"/api/recipes/{r1['id']}/rating", sent)
    s.call("rate unknown recipe", "Pat", "PUT", f"/api/recipes/{ABSENT}/rating", {"stars": 3})
    for who, recipe, favorite in (("Pat", r1, True), ("Kim", r1, True), ("Pat", r3, True), ("Lou", r3, True), ("Rolf", r7, True), ("Pat", r1, True), ("Kim", r1, False), ("Kim", r1, False)):
        s.call(f"favorite {recipe['id']} {favorite} by {who}", who, "PUT", f"/api/recipes/{recipe['id']}/favorite", {"favorite": favorite})
    for step, sent in (("text", {"favorite": "yes"}), ("number", {"favorite": 1}), ("null", {"favorite": None}), ("missing", {})):
        s.call(f"favorite refused: {step}", "Pat", "PUT", f"/api/recipes/{r1['id']}/favorite", sent)
    s.call("favorite unknown recipe", "Pat", "PUT", f"/api/recipes/{ABSENT}/favorite", {"favorite": True})
    s.call("history, nothing eaten", "Pat", "GET", f"/api/recipes/{r1['id']}/history")
    s.call("history, unknown", "Pat", "GET", f"/api/recipes/{ABSENT}/history")
    s.call("planned, nothing", "Pat", "GET", f"/api/recipes/{r1['id']}/planned")
    s.call("planned, unknown", "Pat", "GET", f"/api/recipes/{ABSENT}/planned")

    # --- photos
    photos = {}

    def upload(step, who, recipe, data, name="foto.jpg", mime="image/jpeg", field="file", path=None):
        body, content_type = multipart({}, [(name, data, mime)] if data is not None else [], field=field)
        return s.call(step, who, "POST", path or f"/api/recipes/{recipe['id']}/photo", body, content_type=content_type)

    def photo_of(answer):
        return PHOTO_NAME.search(answer["photo_url"]).group(0) if isinstance(answer, dict) and answer.get("photo_url") else None

    heic = io.BytesIO()
    Image.open(io.BytesIO(picture(2000, 1500))).save(heic, "HEIF")
    for step, recipe, data, name, mime in (
        ("rotated jpeg", r1, rotated_jpeg(3000, 2000), "IMG_1.JPG", "image/jpeg"), ("small png", r2, picture(300, 200, "PNG"), "klein.png", "image/png"),
        ("gif", r3, picture(400, 300, "GIF"), "film.gif", "image/gif"), ("webp", r4, picture(640, 480, "WEBP", lossless=True), "web.webp", "image/webp"),
        ("heic", r5, heic.getvalue(), "IMG_2.HEIC", "image/heic"), ("large square", r6, picture(2500, 2500), "x.jpg", "image/jpeg"),
        ("cmyk", r7, cmyk_jpeg(800, 600), "cmyk.jpg", "image/jpeg"),
    ):
        photos[step] = photo_of(upload(f"photo upload: {step}", "Pat", recipe, data, name, mime))
    upload("photo upload: bmp", "Pat", r4, picture(300, 200, "BMP"), "x.bmp", "image/bmp")
    upload("photo upload: tiff", "Pat", r4, picture(300, 200, "TIFF"), "x.tiff", "image/tiff")
    upload("photo upload: garbage", "Pat", r4, b"not a photo")
    upload("photo upload: cut off", "Pat", r4, picture(2500, 2500)[:5000])
    upload("photo upload: empty", "Pat", r4, b"")
    upload("photo upload: svg", "Pat", r4, b"<svg xmlns='http://www.w3.org/2000/svg'/>", "x.svg", "image/svg+xml")
    upload("photo upload: wrong field", "Pat", r4, picture(100, 100), field="photo")
    upload("photo upload: no file", "Pat", r4, None)
    upload("photo upload: unknown recipe", "Pat", {"id": ABSENT}, picture(100, 100))
    upload("photo upload: no login", None, r4, picture(100, 100))
    upload("photo upload: pretending to be a jpeg", "Pat", r4, picture(100, 100, "PNG"), "x.jpg", "image/jpeg")
    upload("photo upload: too large", "Pat", r4, b"\0" * (25 * 1024 * 1024 + 1))
    upload("photo upload: exactly 25 MiB of garbage", "Pat", r4, b"\0" * (25 * 1024 * 1024))
    body, content_type = multipart({}, [("a.jpg", picture(100, 100), "image/jpeg"), ("b.jpg", picture(120, 100), "image/jpeg")])
    s.call("photo upload: two files", "Pat", "POST", f"/api/recipes/{r4['id']}/photo", body, content_type=content_type)
    s.call("photo upload: not multipart", "Pat", "POST", f"/api/recipes/{r4['id']}/photo", picture(100, 100), content_type="image/jpeg")
    for step, key in (("rotated jpeg", "rotated jpeg"), ("heic", "heic"), ("png", "small png"), ("cmyk", "cmyk")):
        name = photos[key]
        s.call(f"photo file: {step}", None, "GET", f"/api/photos/{name}")
        s.call(f"photo card: {step}", None, "GET", f"/api/photos/{name}?size=card")
    s.call("photo file again", None, "GET", f"/api/photos/{photos['rotated jpeg']}")
    s.call("photo file: HEAD", None, "HEAD", f"/api/photos/{photos['rotated jpeg']}")
    s.call("photo file: outside", None, "GET", f"/api/photos/{photos['rotated jpeg']}", headers=OUTSIDE_IP)
    s.call("photo: size full", None, "GET", f"/api/photos/{photos['heic']}?size=full")
    s.call("photo: size bad", None, "GET", f"/api/photos/{photos['heic']}?size=big")
    s.call("photo: size empty", None, "GET", f"/api/photos/{photos['heic']}?size=")
    s.call("photo: unknown name", None, "GET", f"/api/photos/{'0' * 32}.jpg")
    s.call("photo: bad name", None, "GET", "/api/photos/x.jpg")
    s.call("photo: traversal", None, "GET", "/api/photos/..%2F..%2Fmeals.db")
    s.call("photo: traversal 2", None, "GET", "/api/photos/%2e%2e/meals.db")
    s.call("photo: upper case", None, "GET", f"/api/photos/{photos['heic'].upper()}")
    s.call("photo: no extension", None, "GET", f"/api/photos/{photos['heic'][:32]}")
    s.call("photo: if-none-match", None, "GET", f"/api/photos/{photos['heic']}", headers={"If-None-Match": '"x"'})
    s.call("photo: range", None, "GET", f"/api/photos/{photos['heic']}", headers={"Range": "bytes=0-9"})
    s.call("photo: post", None, "POST", f"/api/photos/{photos['heic']}")
    s.call("photo delete", "Pat", "DELETE", f"/api/recipes/{r7['id']}/photo")
    s.call("photo delete: none there", "Pat", "DELETE", f"/api/recipes/{r7['id']}/photo")
    s.call("photo delete: unknown", "Pat", "DELETE", f"/api/recipes/{ABSENT}/photo")
    s.call("photo, the deleted one", None, "GET", f"/api/photos/{photos['cmyk']}")
    s.call("photo replaced", "Pat", "GET", f"/api/photos/{photos['gif'] or '0' * 32 + '.jpg'}")

    # --- photo links
    web = "http://recipes.example.org"
    for step, link in (
        ("a picture", f"{web}/pic.jpg"), ("a png", f"{web}/pic.png"), ("a page with a picture", f"{web}/og"), ("a recipe page", f"{web}/jsonld"),
        ("a page without one", f"{web}/text"), ("broken picture", f"{web}/broken.jpg"), ("gone", f"{web}/gone"), ("pdf", f"{web}/pdf"),
        ("redirect", f"{web}/redirect"), ("redirect to the home network", f"{web}/redirect-private"), ("redirect to a name at home", f"{web}/redirect-name"),
        ("loop", f"{web}/loop"), ("too big", f"{web}/big"), ("unknown name", "http://nowhere.example.org/x.jpg"),
        ("private ip", "http://192.168.1.5/x.jpg"), ("localhost", "http://localhost/x.jpg"), ("loopback", "http://127.0.0.1/x.jpg"), ("loopback v6", "http://[::1]/x.jpg"),
        ("link-local", "http://169.254.169.254/latest"), ("v6 private", "http://v6.example.org/x"), ("nat64", "http://nat64.example.org/x"),
        ("mapped v4", "http://mapped.example.org/x"), ("a name at home", "http://intern.example.org/x"), ("decimal ip", "http://2130706433/x"),
        ("hex ip", "http://0x7f000001/x"), ("port 8080", f"{web}:8080/x"), ("ftp", "ftp://recipes.example.org/x"), ("file", "file:///etc/passwd"),
        ("javascript", "javascript:alert(1)"), ("no scheme", "recipes.example.org/pic.jpg"), ("credentials", "http://user:pw@recipes.example.org/pic.jpg"),
        ("empty host", "http:///x"), ("blank", "   "), ("long", "http://recipes.example.org/" + "a" * 1000), ("multicast", "http://224.0.0.1/x"), ("unspecified", "http://0.0.0.0/x"),
    ):
        s.call(f"photo link: {step}", "Pat", "POST", f"/api/recipes/{r6['id']}/photo-url", {"url": link})
    s.call("photo link: unknown recipe", "Pat", "POST", f"/api/recipes/{ABSENT}/photo-url", {"url": f"{web}/pic.jpg"})
    s.call("photo link: no url", "Pat", "POST", f"/api/recipes/{r6['id']}/photo-url", {})
    s.call("photo link: null", "Pat", "POST", f"/api/recipes/{r6['id']}/photo-url", {"url": None})
    s.call("photo link: no login", None, "POST", f"/api/recipes/{r6['id']}/photo-url", {"url": f"{web}/pic.jpg"})
    s.call("photo link: slow", "Pat", "POST", f"/api/recipes/{r6['id']}/photo-url", {"url": f"{web}/slow"})
    s.call("photo link: https", "Pat", "POST", f"/api/recipes/{r6['id']}/photo-url", {"url": "https://recipes.example.org/pic.jpg"})

    # --- delete (and what a deleted recipe is)
    gone = s.call("recipe create: to delete", "Pat", "POST", "/api/recipes", {"title": "Weg damit", "servings": 2, "ingredients": [{"name": "Zwiebeln", "amount": 3}]})
    s.call("recipe delete: child", "Kim", "DELETE", f"/api/recipes/{gone['id']}")
    s.call("recipe delete", "Pat", "DELETE", f"/api/recipes/{gone['id']}")
    s.call("recipe delete again", "Pat", "DELETE", f"/api/recipes/{gone['id']}")
    s.call("recipe delete: unknown", "Pat", "DELETE", f"/api/recipes/{ABSENT}")
    s.call("recipe read, deleted", "Kim", "GET", f"/api/recipes/{gone['id']}")
    s.call("recipe update, deleted", "Pat", "PUT", f"/api/recipes/{gone['id']}", {"title": "x", "servings": 1})
    s.call("rate, deleted", "Pat", "PUT", f"/api/recipes/{gone['id']}/rating", {"stars": 3})
    s.call("favorite, deleted", "Pat", "PUT", f"/api/recipes/{gone['id']}/favorite", {"favorite": True})
    s.call("photo, deleted", "Pat", "DELETE", f"/api/recipes/{gone['id']}/photo")
    s.call("history, deleted", "Pat", "GET", f"/api/recipes/{gone['id']}/history")
    s.call("planned, deleted", "Pat", "GET", f"/api/recipes/{gone['id']}/planned")
    s.call("translate, deleted", "Pat", "POST", f"/api/recipes/{gone['id']}/translate")
    s.call("recipes, without the deleted", "Pat", "GET", "/api/recipes")

    return s, dict(r1=r1, r2=r2, r3=r3, r4=r4, r5=r5, r6=r6, r7=r7, gone=gone, ids=ids, photos=photos, day=day, week=week, today=today, monday=monday)


def part_plan(s, c):
    r1, r2, r3, r4, r5, r6, gone = (c[k] for k in ("r1", "r2", "r3", "r4", "r5", "r6", "gone"))
    day, week = c["day"], c["week"]
    monday = c["monday"]
    s.call("plan, this week", "Pat", "GET", "/api/plan")
    s.call("plan, start", "Kim", "GET", f"/api/plan?start={week()}")
    s.call("plan, mid week", "Kim", "GET", f"/api/plan?start={(monday + timedelta(days=3)).isoformat()}")
    s.call("plan, a Sunday", "Kim", "GET", f"/api/plan?start={(monday + timedelta(days=6)).isoformat()}")
    s.call("plan, far away", "Kim", "GET", "/api/plan?start=2040-01-01")
    s.call("plan, long ago", "Kim", "GET", "/api/plan?start=1999-12-31")
    s.call("plan, bad date", "Kim", "GET", "/api/plan?start=2026-13-01")
    s.call("plan, date as text", "Kim", "GET", "/api/plan?start=tomorrow")
    s.call("plan, empty start", "Kim", "GET", "/api/plan?start=")
    s.call("plan, timestamp", "Kim", "GET", f"/api/plan?start={week()}T00:00:00")
    s.call("plan, short date", "Kim", "GET", "/api/plan?start=20261221")
    s.call("plan, year 0", "Kim", "GET", "/api/plan?start=0000-01-01")
    s.call("plan, year 9999", "Kim", "GET", "/api/plan?start=9999-12-31")
    s.call("plan, no login", None, "GET", "/api/plan")

    def add(step, who, **sent):
        return s.call(f"entry add: {step}", who, "POST", "/api/plan/entries", sent)

    e1 = add("recipe, lunch", "Pat", date=day(1), slot="lunch", recipe_id=r1["id"])
    e2 = add("recipe, dinner, people", "Kim", date=day(1), slot="dinner", recipe_id=r2["id"], people=3.5)
    e3 = add("second at the same meal", "Sam", date=day(1), slot="dinner", recipe_id=r3["id"])
    e4 = add("note", "Pat", date=day(1), slot="snack", note="  Bei Oma  ")
    e5 = add("breakfast", "Lou", date=day(2), slot="breakfast", recipe_id=r5["id"], people=2)
    e6 = add("same recipe twice", "Pat", date=day(2), slot="lunch", recipe_id=r1["id"])
    e7 = add("note, people ignored", "Pat", date=day(2), slot="dinner", note="Auswärts essen", people=2)
    e8 = add("next week", "Pat", date=week(1), slot="dinner", recipe_id=r6["id"], people=6)
    e9 = add("next week, note", "Pat", date=week(1), slot="lunch", note="Reste")
    # The past, for what was eaten and what was skipped, and a week to close
    past = [add(f"past {i}", "Pat", date=(monday - timedelta(days=d)).isoformat(), slot=slot, recipe_id=recipe["id"], people=p)
            for i, (d, slot, recipe, p) in enumerate(((3, "dinner", r1, 4), (4, "lunch", r2, 2), (5, "dinner", r3, None), (9, "dinner", r1, 4), (10, "lunch", r4, 1), (16, "dinner", r5, 2), (30, "dinner", r6, 3)))]
    for i, offset in enumerate(range(0, 20)):
        # Lunch and dinner on many days: the slots the counter counts
        add(f"history {i}", "Pat", date=(monday - timedelta(days=28 + offset)).isoformat(), slot="lunch", recipe_id=(r2, r3)[i % 2]["id"])
    add("deleted recipe", "Pat", date=day(3), slot="lunch", recipe_id=gone["id"])
    add("unknown recipe", "Pat", date=day(3), slot="lunch", recipe_id=ABSENT)
    for step, sent in (
        ("nothing", {"date": day(1), "slot": "lunch"}), ("both", {"date": day(1), "slot": "lunch", "recipe_id": r1["id"], "note": "x"}),
        ("blank note", {"date": day(1), "slot": "lunch", "note": "   "}), ("empty note", {"date": day(1), "slot": "lunch", "note": ""}),
        ("empty note and recipe", {"date": day(1), "slot": "lunch", "note": "", "recipe_id": r1["id"]}),
        ("long note", {"date": day(1), "slot": "lunch", "note": "x" * 201}), ("200 note", {"date": day(1), "slot": "lunch", "note": "ä" * 200}),
        ("slot", {"date": day(1), "slot": "brunch", "recipe_id": r1["id"]}), ("no slot", {"date": day(1), "recipe_id": r1["id"]}),
        ("no date", {"slot": "lunch", "recipe_id": r1["id"]}), ("bad date", {"date": "2026-02-30", "slot": "lunch", "recipe_id": r1["id"]}),
        ("date with time", {"date": f"{day(1)}T10:00:00", "slot": "lunch", "recipe_id": r1["id"]}), ("date as number", {"date": 20261221, "slot": "lunch", "recipe_id": r1["id"]}),
        ("people 0.4", {"date": day(1), "slot": "lunch", "recipe_id": r1["id"], "people": 0.4}), ("people 100.5", {"date": day(1), "slot": "lunch", "recipe_id": r1["id"], "people": 100.5}),
        ("people 100", {"date": day(30), "slot": "lunch", "recipe_id": r1["id"], "people": 100}), ("people 0.5", {"date": day(30), "slot": "dinner", "recipe_id": r1["id"], "people": 0.5}),
        ("people text", {"date": day(1), "slot": "lunch", "recipe_id": r1["id"], "people": "4"}), ("people null", {"date": day(31), "slot": "lunch", "recipe_id": r1["id"], "people": None}),
        ("recipe as text", {"date": day(1), "slot": "lunch", "recipe_id": "1"}), ("recipe 0", {"date": day(1), "slot": "lunch", "recipe_id": 0}),
        ("recipe null, note", {"date": day(31), "slot": "dinner", "recipe_id": None, "note": "Pizza"}),
        ("unknown key", {"date": day(1), "slot": "lunch", "recipe_id": r1["id"], "eaten": True}),
    ):
        s.call(f"entry add refused: {step}", "Pat", "POST", "/api/plan/entries", sent)
    s.call("entry add: no JSON", "Pat", "POST", "/api/plan/entries", b"[")
    s.call("entry add: no login", None, "POST", "/api/plan/entries", {"date": day(1), "slot": "lunch", "note": "x"})
    s.call("entry add: outside", "Kim" + OUTSIDE, "POST", "/api/plan/entries", {"date": day(32), "slot": "lunch", "note": "x"})
    s.call("plan, this week with entries", "Pat", "GET", f"/api/plan?start={week()}")
    s.call("plan, next week", "Pat", "GET", f"/api/plan?start={week(1)}")
    s.call("plan, last week", "Pat", "GET", f"/api/plan?start={week(-1)}")
    s.call("plan, four weeks ago", "Pat", "GET", f"/api/plan?start={week(-5)}")
    s.call("plan, far ahead", "Pat", "GET", f"/api/plan?start={week(20)}")

    def patch(step, who, entry, sent):
        return s.call(f"entry patch: {step}", who, "PATCH", f"/api/plan/entries/{entry['id']}", sent)

    patch("move", "Pat", e1, {"date": day(3), "slot": "dinner"})
    patch("move to the same", "Pat", e1, {"date": day(3), "slot": "dinner"})
    patch("slot only", "Pat", e1, {"slot": "lunch"})
    patch("date only", "Pat", e1, {"date": day(4)})
    patch("position", "Pat", e3, {"position": 5})
    patch("position 0", "Pat", e3, {"position": 0})
    patch("position and move", "Pat", e3, {"position": 2, "slot": "snack"})
    patch("people", "Kim", e2, {"people": 5})
    patch("people on a note", "Kim", e4, {"people": 5})
    patch("note", "Kim", e4, {"note": " Bei Opa "})
    patch("note on a recipe", "Kim", e2, {"note": "x"})
    patch("eaten false", "Pat", past[0], {"eaten": False})
    patch("eaten false 2", "Pat", past[1], {"eaten": False})
    patch("eaten true", "Pat", past[1], {"eaten": True})
    patch("empty", "Pat", e5, {})
    patch("nulls", "Pat", e5, {"date": None, "slot": None, "position": None, "people": None, "note": None, "eaten": None})
    patch("all", "Pat", e6, {"date": day(5), "slot": "dinner", "position": 1, "people": 8, "eaten": True})
    patch("bad slot", "Pat", e5, {"slot": "brunch"})
    patch("bad date", "Pat", e5, {"date": "x"})
    patch("negative position", "Pat", e5, {"position": -1})
    patch("people 0", "Pat", e5, {"people": 0})
    patch("people 0.5", "Pat", e5, {"people": 0.5})
    patch("blank note", "Pat", e4, {"note": " "})
    patch("long note", "Pat", e4, {"note": "x" * 201})
    patch("eaten as text", "Pat", e5, {"eaten": "yes"})
    patch("eaten as number", "Pat", e5, {"eaten": 1})
    patch("position as float", "Pat", e5, {"position": 1.5})
    patch("position as 2.0", "Pat", e5, {"position": 2.0})
    patch("position big", "Pat", e5, {"position": 10 ** 12})
    patch("recipe_id ignored", "Pat", e5, {"recipe_id": r1["id"]})
    s.call("entry patch: unknown", "Pat", "PATCH", f"/api/plan/entries/{ABSENT}", {"eaten": True})
    s.call("entry patch: text id", "Pat", "PATCH", "/api/plan/entries/abc", {"eaten": True})
    s.call("entry patch: no login", None, "PATCH", f"/api/plan/entries/{e5['id']}", {"eaten": True})
    gone = s.call("entry add: to delete", "Pat", "POST", "/api/plan/entries", {"date": day(33), "slot": "dinner", "note": "weg damit"})
    if isinstance(gone, dict) and "id" in gone:
        s.call("entry delete: no login", None, "DELETE", f"/api/plan/entries/{gone['id']}")
        s.call("entry delete", "Kim", "DELETE", f"/api/plan/entries/{gone['id']}")
        s.call("entry delete again", "Kim", "DELETE", f"/api/plan/entries/{gone['id']}")
    s.call("entry delete: unknown", "Pat", "DELETE", f"/api/plan/entries/{ABSENT}")
    s.call("entry delete: text id", "Pat", "DELETE", "/api/plan/entries/abc")
    s.call("entry delete: outside", "Pat" + OUTSIDE, "DELETE", f"/api/plan/entries/{e5['id']}")
    s.call("plan after changes", "Pat", "GET", f"/api/plan?start={week()}")
    s.call("recipe history", "Pat", "GET", f"/api/recipes/{r1['id']}/history")
    s.call("recipe history 2", "Pat", "GET", f"/api/recipes/{r2['id']}/history")
    s.call("recipe planned", "Pat", "GET", f"/api/recipes/{r1['id']}/planned")
    s.call("recipe planned 2", "Pat", "GET", f"/api/recipes/{r6['id']}/planned")
    s.call("recipe planned 3", "Pat", "GET", f"/api/recipes/{r4['id']}/planned")
    s.call("plan, last week, needs closing", "Pat", "GET", f"/api/plan?start={week()}")

    # --- closing
    s.call("close: this week", "Pat", "POST", "/api/plan/close", {"start": week()})
    s.call("close: next week", "Pat", "POST", "/api/plan/close", {"start": week(1)})
    s.call("close: mid week of the future", "Pat", "POST", "/api/plan/close", {"start": (monday + timedelta(days=9)).isoformat()})
    s.call("close: bad", "Pat", "POST", "/api/plan/close", {"start": "x"})
    s.call("close: no start", "Pat", "POST", "/api/plan/close", {})
    s.call("close: null", "Pat", "POST", "/api/plan/close", {"start": None})
    s.call("close: no login", None, "POST", "/api/plan/close", {"start": week(-1)})
    s.call("close: last week", "Kim", "POST", "/api/plan/close", {"start": week(-1)})
    s.call("close: last week again", "Pat", "POST", "/api/plan/close", {"start": week(-1)})
    s.call("close: a Wednesday of the week before", "Pat", "POST", "/api/plan/close", {"start": (monday - timedelta(days=11)).isoformat()})
    s.call("close: nothing planned", "Pat", "POST", "/api/plan/close", {"start": week(-9)})
    s.call("close: long ago", "Pat", "POST", "/api/plan/close", {"start": "1999-01-04"})
    s.call("plan, closed", "Pat", "GET", f"/api/plan?start={week(-1)}")
    s.call("plan, closed 2", "Pat", "GET", f"/api/plan?start={week()}")
    s.call("history", "Kim", "GET", "/api/plan/history")
    for step, query in (
        ("weeks 1", "weeks=1"), ("weeks 3", "weeks=3"), ("weeks 52", "weeks=52"), ("weeks 0", "weeks=0"), ("weeks 53", "weeks=53"), ("weeks text", "weeks=x"),
        ("weeks 2.0", "weeks=2.0"), ("before", f"before={week()}"), ("before mid week", f"before={(monday - timedelta(days=2)).isoformat()}"),
        ("before far", "before=2040-01-01"), ("before long ago", "before=2000-01-01"), ("before bad", "before=x"), ("before empty", "before="),
    ):
        s.call(f"history: {step}", "Kim", "GET", f"/api/plan/history?{query}")
    s.call("history: no login", None, "GET", "/api/plan/history")
    s.call("recipe history, eaten", "Pat", "GET", f"/api/recipes/{r1['id']}/history")
    s.call("recipes, with what was eaten", "Pat", "GET", "/api/recipes")
    c["entries"] = dict(e1=e1, e2=e2, e3=e3, e4=e4, e5=e5, e6=e6, e7=e7, e8=e8, e9=e9, past=past)


def part_suggestions(s, c):
    r1, r2, r3, r4, r5, r6 = (c[k] for k in ("r1", "r2", "r3", "r4", "r5", "r6"))
    for tab in ("favorites", "long_ago", "new", "again"):
        for who in ("Pat", "Kim"):
            s.call(f"suggestions: {tab} as {who}", who, "GET", f"/api/suggestions?tab={tab}")
        for slot in ("breakfast", "snack", "lunch", "dinner"):
            s.call(f"suggestions: {tab} for {slot}", "Pat", "GET", f"/api/suggestions?tab={tab}&slot={slot}")
        s.call(f"suggestions: {tab}, q", "Pat", "GET", f"/api/suggestions?tab={tab}&q=a")
        s.call(f"suggestions: {tab}, tag", "Pat", "GET", f"/api/suggestions?tab={tab}&tag=Pasta")
        s.call(f"suggestions: {tab}, limit 1", "Pat", "GET", f"/api/suggestions?tab={tab}&limit=1")
    for step, query in (
        ("no tab", ""), ("bad tab", "tab=other"), ("empty tab", "tab="), ("limit 0", "tab=new&limit=0"), ("limit 201", "tab=new&limit=201"), ("limit 200", "tab=new&limit=200"),
        ("limit text", "tab=new&limit=x"), ("bad slot", "tab=new&slot=brunch"), ("empty slot", "tab=new&slot="), ("limit 2.5", "tab=new&limit=2.5"),
    ):
        s.call(f"suggestions refused: {step}", "Pat", "GET", f"/api/suggestions?{query}")
    s.call("suggestions: no login", None, "GET", "/api/suggestions?tab=new")

    for step, query in (
        ("one", "have=Kartoffeln"), ("two", "have=Kartoffeln&have=Rahm"), ("cook now", "have=Kartoffeln&have=Rahm&mode=cook_now"),
        ("synonym", "have=Erdäpfel"), ("plural", "have=Zwiebel"), ("case", "have=ÄPFEL"), ("blank", "have=%20"), ("none", ""), ("nothing found", "have=Kaviar"),
        ("bad mode", "have=Kartoffeln&mode=other"), ("21 words", "&".join(f"have=w{i}" for i in range(21))), ("20 words", "&".join(f"have=w{i}" for i in range(20))),
        ("long word", "have=" + "x" * 500), ("staple", "have=Salz"), ("unicode", "have=%F0%9F%98%80"), ("same twice", "have=Rahm&have=rahm"), ("ingredient of Blech", "have=Zucker&mode=cook_now"),
        ("bunch", "have=Petersilie&have=Rüebli&mode=cook_now"),
    ):
        s.call(f"use-up: {step}", "Pat", "GET", f"/api/use-up?{query}")
    s.call("use-up: as child", "Kim", "GET", "/api/use-up?have=Kartoffeln")
    s.call("use-up: no login", None, "GET", "/api/use-up?have=Kartoffeln")
    for q in ("kart", "Kart", "ä", "zwie", "", " ", "%25", "a"):
        s.call(f"ingredient names: {q!r}", "Pat", "GET", f"/api/ingredient-names?q={q}")
    s.call("ingredient names: no q", "Pat", "GET", "/api/ingredient-names")
    s.call("ingredient names: no login", None, "GET", "/api/ingredient-names?q=a")


def part_shopping(s, c):
    r1, r2, r3, r6 = c["r1"], c["r2"], c["r3"], c["r6"]
    e = c["entries"]
    week, monday = c["week"], c["monday"]
    s.call("shopping: none", "Pat", "GET", "/api/shopping")
    s.call("shopping: as child", "Kim", "GET", "/api/shopping")
    s.call("shopping: no login", None, "GET", "/api/shopping")
    s.call("shopping: outside", "Pat" + OUTSIDE, "GET", "/api/shopping")
    s.call("shopping: nothing to tick", "Pat", "PUT", f"/api/shopping/meals/{e['e1']['id']}", {"ticked": True})
    s.call("shopping: no list, line", "Pat", "PUT", "/api/shopping/lines", {"key": "x", "buy": False})
    s.call("shopping: no list, extra", "Pat", "POST", "/api/shopping/extras", {"name": "Brot"})
    s.call("shopping: no list, remove extra", "Pat", "DELETE", "/api/shopping/extras/1")
    s.call("shopping: no list, send", "Pat", "POST", "/api/shopping/send", {"version": "x", "specs": {}})
    s.call("shopping: discard, none", "Pat", "DELETE", "/api/shopping")
    s.call("shopping start: child", "Kim", "POST", "/api/shopping", {"week_start": week()})
    for step, sent in (("not a week start", {"week_start": (monday + timedelta(days=2)).isoformat()}), ("bad date", {"week_start": "x"}), ("missing", {}), ("null", {"week_start": None}),
                       ("replace as text", {"week_start": week(), "replace": "yes"}), ("replace as number", {"week_start": week(), "replace": 2})):
        s.call(f"shopping start refused: {step}", "Pat", "POST", "/api/shopping", sent)
    started = s.call("shopping start", "Pat", "POST", "/api/shopping", {"week_start": week()})
    s.call("shopping start again", "Sam", "POST", "/api/shopping", {"week_start": week()})
    s.call("shopping start: other week", "Pat", "POST", "/api/shopping", {"week_start": week(1)})
    s.call("shopping read", "Sam", "GET", "/api/shopping")
    meal = next((m for m in (started or {}).get("meals", [])), None)
    s.call("shopping: untick", "Pat", "PUT", f"/api/shopping/meals/{e['e1']['id']}", {"ticked": False})
    s.call("shopping: untick again", "Sam", "PUT", f"/api/shopping/meals/{e['e1']['id']}", {"ticked": False})
    s.call("shopping: tick", "Pat", "PUT", f"/api/shopping/meals/{e['e1']['id']}", {"ticked": True})
    s.call("shopping: tick again", "Pat", "PUT", f"/api/shopping/meals/{e['e1']['id']}", {"ticked": True})
    s.call("shopping: a note", "Pat", "PUT", f"/api/shopping/meals/{e['e4']['id']}", {"ticked": True})
    s.call("shopping: next week's meal", "Pat", "PUT", f"/api/shopping/meals/{e['e8']['id']}", {"ticked": True})
    s.call("shopping: unknown meal", "Pat", "PUT", f"/api/shopping/meals/{ABSENT}", {"ticked": True})
    s.call("shopping: tick, bad body", "Pat", "PUT", f"/api/shopping/meals/{e['e1']['id']}", {"ticked": "yes"})
    s.call("shopping: tick, no body", "Pat", "PUT", f"/api/shopping/meals/{e['e1']['id']}", {})
    s.call("shopping: tick, text id", "Pat", "PUT", "/api/shopping/meals/abc", {"ticked": True})
    s.call("shopping: tick, child", "Kim", "PUT", f"/api/shopping/meals/{e['e1']['id']}", {"ticked": True})
    for entry in ("e2", "e3", "e5", "e6"):
        s.call(f"shopping: tick {entry}", "Pat", "PUT", f"/api/shopping/meals/{e[entry]['id']}", {"ticked": True})
    lines = (s.call("shopping read 2", "Pat", "GET", "/api/shopping") or {}).get("list", {}).get("lines", [])
    keys = [line["key"] for line in lines]
    for key in keys[:3]:
        s.call(f"shopping: drop {key}", "Pat", "PUT", "/api/shopping/lines", {"key": key, "buy": False})
    if keys:
        s.call("shopping: keep", "Sam", "PUT", "/api/shopping/lines", {"key": keys[0], "buy": True})
        s.call("shopping: default", "Sam", "PUT", "/api/shopping/lines", {"key": keys[1], "buy": None})
    s.call("shopping: unknown key", "Pat", "PUT", "/api/shopping/lines", {"key": "unbekannt", "buy": True})
    s.call("shopping: key 200", "Pat", "PUT", "/api/shopping/lines", {"key": "k" * 200, "buy": True})
    s.call("shopping: key 201", "Pat", "PUT", "/api/shopping/lines", {"key": "k" * 201, "buy": True})
    s.call("shopping: empty key", "Pat", "PUT", "/api/shopping/lines", {"key": "", "buy": True})
    s.call("shopping: buy missing", "Pat", "PUT", "/api/shopping/lines", {"key": "x"})
    s.call("shopping: buy text", "Pat", "PUT", "/api/shopping/lines", {"key": "x", "buy": "yes"})
    s.call("shopping: line, child", "Kim", "PUT", "/api/shopping/lines", {"key": "x", "buy": True})
    extra1 = s.call("shopping: extra", "Pat", "POST", "/api/shopping/extras", {"name": "  Brot  ", "amount": " 2 Stück "})
    s.call("shopping: extra, a staple", "Pat", "POST", "/api/shopping/extras", {"name": "Salz"})
    s.call("shopping: extra, of a line", "Pat", "POST", "/api/shopping/extras", {"name": "Kartoffeln", "amount": "1 kg"})
    s.call("shopping: extra, same name", "Pat", "POST", "/api/shopping/extras", {"name": "brot", "amount": "1"})
    s.call("shopping: extra, unicode", "Pat", "POST", "/api/shopping/extras", {"name": "Äpfel 😀", "amount": ""})
    for step, sent in (("no name", {"amount": "1"}), ("blank", {"name": " "}), ("long name", {"name": "x" * 101}), ("100 name", {"name": "ü" * 100}), ("long amount", {"name": "x", "amount": "y" * 51}),
                       ("amount null", {"name": "x", "amount": None}), ("name null", {"name": None}), ("amount number", {"name": "x", "amount": 5})):
        s.call(f"shopping extra refused: {step}", "Pat", "POST", "/api/shopping/extras", sent)
    s.call("shopping: extra, child", "Kim", "POST", "/api/shopping/extras", {"name": "x"})
    shopping = (s.call("shopping read 3", "Pat", "GET", "/api/shopping") or {}).get("list") or {}
    extra_ids = [x["id"] for x in shopping.get("extras", [])]
    if extra_ids:
        s.call("shopping: remove extra", "Pat", "DELETE", f"/api/shopping/extras/{extra_ids[0]}")
        s.call("shopping: remove extra again", "Pat", "DELETE", f"/api/shopping/extras/{extra_ids[0]}")
    s.call("shopping: remove unknown extra", "Pat", "DELETE", f"/api/shopping/extras/{ABSENT}")
    s.call("shopping: remove extra, text id", "Pat", "DELETE", "/api/shopping/extras/x")
    s.call("shopping: remove extra, child", "Kim", "DELETE", f"/api/shopping/extras/{extra_ids[-1] if extra_ids else 1}")

    # a meal moved out of the week loses its tick
    s.call("plan: move a ticked meal away", "Pat", "PATCH", f"/api/plan/entries/{e['e6']['id']}", {"date": week(2)})
    s.call("shopping read 4", "Pat", "GET", "/api/shopping")

    # Bring!
    s.call("bring: not set up", "Pat", "GET", "/api/bring")
    s.call("bring: as child", "Kim", "GET", "/api/bring")
    s.call("bring: lists, not set up", "Pat", "GET", "/api/bring/lists")
    s.call("bring: choose, not set up", "Pat", "PUT", "/api/bring/list", {"uuid": "fake-home"})
    s.call("bring: send, not set up", "Pat", "POST", "/api/shopping/send", {"version": "x", "specs": {}})
    s.call("bring: logout, not set up", "Pat", "DELETE", "/api/bring")
    s.call("bring: login wrong", "Pat", "POST", "/api/bring/login", {"email": "pat@example.org", "password": "wrong"})
    for step, sent in (("short email", {"email": "ab", "password": "x"}), ("long email", {"email": "a" * 201, "password": "x"}), ("no password", {"email": "pat@example.org"}),
                       ("empty password", {"email": "pat@example.org", "password": ""}), ("long password", {"email": "pat@example.org", "password": "x" * 201}),
                       ("blank email", {"email": "   ", "password": "x"}), ("null", {"email": None, "password": None})):
        s.call(f"bring login refused: {step}", "Pat", "POST", "/api/bring/login", sent)
    s.call("bring: login as child", "Kim", "POST", "/api/bring/login", {"email": "kim@example.org", "password": "x"})
    s.call("bring: login", "Pat", "POST", "/api/bring/login", {"email": "  pat@example.org ", "password": "geheim"})
    s.call("bring: read", "Sam", "GET", "/api/bring")
    s.call("bring: lists", "Sam", "GET", "/api/bring/lists")
    s.call("bring: choose unknown", "Pat", "PUT", "/api/bring/list", {"uuid": "nope"})
    s.call("bring: choose empty", "Pat", "PUT", "/api/bring/list", {"uuid": ""})
    s.call("bring: choose long", "Pat", "PUT", "/api/bring/list", {"uuid": "u" * 65})
    s.call("bring: send, no list chosen", "Pat", "POST", "/api/shopping/send", {"version": "x", "specs": {}})
    s.call("bring: choose", "Pat", "PUT", "/api/bring/list", {"uuid": "fake-home"})
    s.call("bring: send, stale version", "Pat", "POST", "/api/shopping/send", {"version": "x", "specs": {}})
    s.call("bring: send, bad body", "Pat", "POST", "/api/shopping/send", {"version": "x" * 101, "specs": {}})
    s.call("bring: send, bad specs", "Pat", "POST", "/api/shopping/send", {"version": "x", "specs": {"a": "b" * 201}})
    s.call("bring: send, long spec key", "Pat", "POST", "/api/shopping/send", {"version": "x", "specs": {"a" * 201: "b"}})
    s.call("bring: send, child", "Kim", "POST", "/api/shopping/send", {"version": "x", "specs": {}})
    shopping = (s.call("shopping read 5", "Pat", "GET", "/api/shopping") or {}).get("list") or {}
    # Everything dropped: nothing to send
    for line in shopping.get("lines", []):
        s.call(f"shopping: drop all, {line['key']}", "Pat", "PUT", "/api/shopping/lines", {"key": line["key"], "buy": False})
    empty = (s.call("shopping read 6", "Pat", "GET", "/api/shopping") or {}).get("list") or {}
    s.call("bring: send, nothing to send", "Pat", "POST", "/api/shopping/send", {"version": empty.get("version", "x"), "specs": {}})
    for line in shopping.get("lines", []):
        s.call(f"shopping: keep all, {line['key']}", "Pat", "PUT", "/api/shopping/lines", {"key": line["key"], "buy": None})
    s.call("shopping: an item that fails", "Pat", "POST", "/api/shopping/extras", {"name": "FAIL"})
    failing = (s.call("shopping read 7", "Pat", "GET", "/api/shopping") or {}).get("list") or {}
    s.call("bring: send, Bring! fails", "Pat", "POST", "/api/shopping/send", {"version": failing.get("version", "x"), "specs": {}})
    fail_extra = [x["id"] for x in failing.get("extras", []) if x["name"] == "FAIL"]
    if fail_extra:
        s.call("shopping: remove the failing item", "Pat", "DELETE", f"/api/shopping/extras/{fail_extra[0]}")
    ready = (s.call("shopping read 8", "Pat", "GET", "/api/shopping") or {}).get("list") or {}
    specs = {line["key"]: f"{line['key']} spec" for line in ready.get("lines", [])}
    s.call("bring: send", "Sam", "POST", "/api/shopping/send", {"version": ready.get("version", "x"), "specs": specs})
    s.call("shopping: after the send", "Pat", "GET", "/api/shopping")
    s.call("bring: send, list gone", "Pat", "POST", "/api/shopping/send", {"version": "x", "specs": {}})
    # a replacement and a discard
    s.call("shopping start 2", "Pat", "POST", "/api/shopping", {"week_start": week(1)})
    s.call("shopping start: other week, replace", "Pat", "POST", "/api/shopping", {"week_start": week(), "replace": True})
    s.call("shopping start: replace, same week", "Pat", "POST", "/api/shopping", {"week_start": week(), "replace": True})
    s.call("shopping discard: child", "Kim", "DELETE", "/api/shopping")
    s.call("shopping discard", "Pat", "DELETE", "/api/shopping")
    s.call("shopping discard again", "Pat", "DELETE", "/api/shopping")
    s.call("shopping start: a week without meals", "Pat", "POST", "/api/shopping", {"week_start": week(-3)})
    s.call("shopping read: a week without meals", "Pat", "GET", "/api/shopping")
    s.call("shopping send: empty week", "Pat", "POST", "/api/shopping/send", {"version": "x", "specs": {}})
    s.call("shopping discard 2", "Pat", "DELETE", "/api/shopping")
    s.call("shopping start 3", "Pat", "POST", "/api/shopping", {"week_start": week()})
    s.call("bring: logout, child", "Kim", "DELETE", "/api/bring")
    s.call("bring: logout", "Pat", "DELETE", "/api/bring")
    s.call("bring: read after logout", "Pat", "GET", "/api/bring")
    s.call("bring: login again", "Sam", "POST", "/api/bring/login", {"email": "sam@example.org", "password": "geheim"})
    s.call("shopping: read, with Bring!", "Pat", "GET", "/api/shopping")


WEB = "http://recipes.example.org"
SWISSMILK_RECIPE = "https://www.swissmilk.ch/de/rezepte-kochideen/rezepte/LM_div_0812_03/kartoffelgratin/"


def part_inbox(s, c, wire=False):
    r1 = c["r1"]
    counter = iter(range(1, 1000))

    def mail_id():
        return f"<contract-{next(counter)}@example.org>"

    def inbound(step, raw, secret=SECRET, headers=None, **more):
        sent = ({"X-Inbound-Secret": secret} if secret is not None else {}) | (headers or {})
        return s.call(step, None, "POST", "/api/inbound", raw, headers=sent, content_type="message/rfc822", **more)

    inbound("inbound: wrong secret", a_mail(message_id=mail_id()), secret="nope")
    inbound("inbound: no secret", a_mail(message_id=mail_id()), secret=None)
    inbound("inbound: empty secret", a_mail(message_id=mail_id()), secret="")
    inbound("inbound: secret with a space", a_mail(message_id=mail_id()), secret=SECRET + " ")
    inbound("inbound: unknown sender", a_mail(from_addr="stranger@example.com", message_id=mail_id()))
    inbound("inbound: a sender in capitals", a_mail(from_addr="PAT@Example.ORG", subject="Grossbuchstaben", message_id=mail_id()))
    inbound("inbound: garbage", b"\x00\x01 no mail at all")
    inbound("inbound: empty", b"")
    inbound("inbound: no From", b"Subject: x\r\nMessage-ID: <nofrom@example.org>\r\n\r\nhi")
    inbound("inbound: Noa has no address", a_mail(from_addr="noa@example.org", message_id=mail_id()))
    inbound("inbound: too big", b"x" * (25 * 1024 * 1024 + 1))
    inbound("inbound: no login needed, with a bearer", a_mail(from_addr="stranger@example.com", message_id=mail_id()), headers={"Authorization": "Bearer x"})
    s.call("inbound: wrong content type", None, "POST", "/api/inbound", a_mail(from_addr="stranger@example.com"), headers={"X-Inbound-Secret": SECRET}, content_type="text/plain")
    s.call("inbound: GET", None, "GET", "/api/inbound")
    s.call("inbox: nothing yet", "Pat", "GET", "/api/inbox")
    s.call("inbox count: nothing", "Pat", "GET", "/api/inbox/count")

    m1 = inbound("inbound: Pat, a recipe link", a_mail(subject="Kürbissuppe", text="Probier das", message_id="<link@example.org>", links=[f"{WEB}/jsonld"]))
    inbound("inbound: duplicate", a_mail(subject="Kürbissuppe", text="Probier das", message_id="<link@example.org>", links=[f"{WEB}/jsonld"]))
    m2 = inbound("inbound: Pat, pictures", a_mail(subject="Screenshot", text="", message_id="<pics@example.org>", images=[("eins.png", picture(600, 400, "PNG")), ("zwei.png", picture(300, 200, "PNG"))]))
    m3 = inbound("inbound: Kim, text", a_mail(from_addr="kim@example.org", subject="Omas Kuchen", text="200 g Mehl, 3 Eier, 100 g Zucker. 40 Minuten backen.", message_id="<kim@example.org>"))
    m4 = inbound("inbound: Pat, a page without a recipe", a_mail(subject="Blog", text="Schau", message_id="<blog@example.org>", links=[f"{WEB}/text"]))
    m5 = inbound("inbound: Pat, a link and pictures", a_mail(subject="Beides", text="", message_id="<both@example.org>", links=[f"{WEB}/jsonld"], images=[("a.png", picture(100, 100, "PNG"))]))
    m6 = inbound("inbound: Pat, a link at home", a_mail(subject="Intern", text="Hier", message_id="<intern@example.org>", links=["http://192.168.1.5/x", f"{WEB}/redirect-private"]))
    m7 = inbound("inbound: Pat, html only", a_mail(subject="Nur HTML", text="x", message_id="<html@example.org>", html="<html><body><p>Rezept: Reis mit Wasser, 20 Minuten.</p><a href='http://recipes.example.org/blog'>hier</a></body></html>"))
    m8 = inbound("inbound: Pat, 25 MiB", a_mail(subject="Gross", text="Grosse Mail\n" + ("x" * 75 + "\n") * ((25 * 1024 * 1024 - 6000) // 76), message_id="<big@example.org>"))
    m9 = inbound("inbound: Pat, many links", a_mail(subject="Viele Links", text="", message_id="<links@example.org>", links=[f"{WEB}/gone", "http://facebook.com/x", f"{WEB}/loop", f"{WEB}/blog", f"{WEB}/jsonld"]))
    m10 = inbound("inbound: Pat, no subject", a_mail(subject="", text="Nur Text: Brot, Mehl, Wasser", message_id="<nosubject@example.org>"))
    s.call("inbox count", "Pat", "GET", "/api/inbox/count")
    s.call("inbox count as child", "Kim", "GET", "/api/inbox/count")
    s.call("inbox count as other child", "Lou", "GET", "/api/inbox/count")
    s.call("inbox", "Pat", "GET", "/api/inbox")
    s.call("inbox as child", "Kim", "GET", "/api/inbox")
    s.call("inbox as other child", "Lou", "GET", "/api/inbox")
    s.call("inbox, no login", None, "GET", "/api/inbox")
    s.call("inbox count, no login", None, "GET", "/api/inbox/count")
    ids = {k: (m or {}).get("id") for k, m in (("m1", m1), ("m2", m2), ("m3", m3), ("m4", m4), ("m5", m5), ("m6", m6), ("m7", m7), ("m8", m8), ("m9", m9), ("m10", m10))}
    s.call("inbox item", "Pat", "GET", f"/api/inbox/{ids['m1']}")
    s.call("inbox item: own as child", "Kim", "GET", f"/api/inbox/{ids['m3']}")
    s.call("inbox item: another's as child", "Lou", "GET", f"/api/inbox/{ids['m3']}")
    s.call("inbox item: a parent's as child", "Kim", "GET", f"/api/inbox/{ids['m1']}")
    s.call("inbox item: unknown", "Pat", "GET", f"/api/inbox/{ABSENT}")
    s.call("inbox item: text id", "Pat", "GET", "/api/inbox/abc")
    s.call("inbox item: zero", "Pat", "GET", "/api/inbox/0")
    s.call("inbox item: outside", "Pat" + OUTSIDE, "GET", f"/api/inbox/{ids['m1']}")
    for step, item, index in (("first", "m2", 0), ("second", "m2", 1), ("out of range", "m2", 2), ("negative", "m2", -1), ("text id", "m2", "x"), ("the text part", "m1", 0), ("of a child's", "m3", 0), ("of a link and picture", "m5", 0)):
        s.call(f"attachment: {step}", "Pat", "GET", f"/api/inbox/{ids[item]}/attachments/{index}")
        s.call(f"thumb: {step}", "Pat", "GET", f"/api/inbox/{ids[item]}/attachments/{index}/thumb")
    s.call("thumb again", "Pat", "GET", f"/api/inbox/{ids['m2']}/attachments/0/thumb")
    s.call("attachment: as a child that may not see it", "Kim", "GET", f"/api/inbox/{ids['m2']}/attachments/0")
    s.call("attachment: no login", None, "GET", f"/api/inbox/{ids['m2']}/attachments/0")
    s.call("attachment: unknown item", "Pat", "GET", f"/api/inbox/{ABSENT}/attachments/0")
    s.call("raw", "Pat", "GET", f"/api/inbox/{ids['m1']}/raw")
    s.call("raw: child", "Kim", "GET", f"/api/inbox/{ids['m3']}/raw")
    s.call("raw: unknown", "Pat", "GET", f"/api/inbox/{ABSENT}/raw")
    s.call("raw: no login", None, "GET", f"/api/inbox/{ids['m1']}/raw")
    s.call("process: child", "Kim", "POST", f"/api/inbox/{ids['m3']}/process")
    s.call("process: unknown", "Pat", "POST", f"/api/inbox/{ABSENT}/process")
    s.call("process: no login", None, "POST", f"/api/inbox/{ids['m1']}/process")

    def process(step, who, key):
        if ids[key] is None:
            return s.call(f"{step}: process", who, "POST", f"/api/inbox/{ABSENT}/process")
        started = s.call(f"{step}: process", who, "POST", f"/api/inbox/{ids[key]}/process")
        return s.wait_item(step, who, started or {"id": ids[key]})

    d1 = process("mail with a recipe link", "Pat", "m1")
    process("mail with pictures", "Pat", "m2")
    d3 = process("child's text mail", "Sam", "m3")
    process("page without a recipe", "Pat", "m4")
    process("link and pictures", "Pat", "m5")
    process("links at home", "Pat", "m6")
    process("html only", "Pat", "m7")
    process("25 MiB mail", "Pat", "m8")
    process("many links", "Pat", "m9")
    process("no subject", "Pat", "m10")
    s.call("raw, after", "Pat", "GET", f"/api/inbox/{ids['m2']}/raw")
    s.call("inbox, after the imports", "Pat", "GET", "/api/inbox")
    s.call("inbox count, after", "Pat", "GET", "/api/inbox/count")

    # pasted links
    urls = {}
    for step, link in (
        ("a recipe page", f"{WEB}/jsonld"), ("a blog", f"{WEB}/blog"), ("swissmilk-like", f"{WEB}/like"), ("no recipe", f"{WEB}/none"), ("text only", f"{WEB}/text"),
        ("gone", f"{WEB}/gone"), ("redirect", f"{WEB}/redirect"), ("redirect to the home network", f"{WEB}/redirect-private"), ("redirect to a name at home", f"{WEB}/redirect-name"),
        ("loop", f"{WEB}/loop"), ("too big", f"{WEB}/big"), ("just small enough", f"{WEB}/almost"), ("pdf", f"{WEB}/pdf"), ("unknown name", "http://nowhere.example.org/x"),
        ("private ip", "http://192.168.1.5/x"), ("v6 private", "http://v6.example.org/x"), ("nat64", "http://nat64.example.org/x"), ("mapped v4", "http://mapped.example.org/x"),
        ("facebook", "https://www.facebook.com/groups/x/posts/1"), ("swissmilk recipe", SWISSMILK_RECIPE), ("swissmilk, moved", "https://www.swissmilk.ch/de/rezepte-kochideen/rezepte/LM_moved/kartoffelgratin/"),
        ("swissmilk, away", "https://www.swissmilk.ch/de/rezepte-kochideen/rezepte/LM_away/kartoffelgratin/"), ("swissmilk, gone", "https://www.swissmilk.ch/de/rezepte-kochideen/rezepte/LM_gone/x/"),
        ("swissmilk, http", "http://www.swissmilk.ch/de/rezepte-kochideen/rezepte/LM_http/x/"), ("swissmilk, bare", "https://swissmilk.ch/de/rezepte-kochideen/rezepte/LM_bare/x/"),
        ("swissmilk, other language", "https://www.swissmilk.ch/fr/recettes-idees/recettes/LM_div_0812_03/gratin/"), ("swissmilk, a page", "https://www.swissmilk.ch/de/"),
    ):
        added = s.call(f"url: {step}", "Pat", "POST", "/api/inbox/urls", {"url": link})
        urls[step] = added
        if isinstance(added, dict) and "id" in added:
            s.wait_item(f"url: {step}", "Pat", added)
    s.call("url: the same swissmilk recipe again", "Pat", "POST", "/api/inbox/urls", {"url": SWISSMILK_RECIPE})
    for step, sent in (("empty", {"url": ""}), ("blank", {"url": "   "}), ("no url", {}), ("ftp", {"url": "ftp://x.example/y"}), ("javascript", {"url": "javascript:x"}),
                       ("no host", {"url": "http://"}), ("port", {"url": "http://recipes.example.org:8080/x"}), ("port 80", {"url": "http://recipes.example.org:80/jsonld"}),
                       ("long", {"url": "http://x.example/" + "a" * 1000}), ("1000", {"url": "http://x.example/" + "a" * 982}), ("bad port", {"url": "http://x.example:abc/"}),
                       ("brackets", {"url": "http://[::1/x"}), ("null", {"url": None}), ("number", {"url": 5}), ("credentials", {"url": "http://u:p@recipes.example.org/jsonld"}),
                       ("spaces around", {"url": "  http://recipes.example.org/jsonld  "}), ("upper case scheme", {"url": "HTTP://recipes.example.org/jsonld"}),
                       ("fragment", {"url": "http://recipes.example.org/jsonld#x"}), ("query", {"url": "http://recipes.example.org/jsonld?a=b&c=d"}), ("unicode host", {"url": "http://rezépte.example.org/x"})):
        added = s.call(f"url refused: {step}", "Pat", "POST", "/api/inbox/urls", sent)
        if isinstance(added, dict) and "id" in added:
            s.wait_item(f"url refused: {step}", "Pat", added)
    kim_url = s.call("url: by a child", "Kim", "POST", "/api/inbox/urls", {"url": f"{WEB}/blog"})
    s.call("url: by a child, read", "Kim", "GET", f"/api/inbox/{(kim_url or {}).get('id', ABSENT)}")
    s.call("url: no login", None, "POST", "/api/inbox/urls", {"url": f"{WEB}/blog"})
    s.call("url: outside", "Pat" + OUTSIDE, "POST", "/api/inbox/urls", {"url": f"{WEB}/jsonld"})
    kim_swissmilk = s.call("url: swissmilk by a child", "Kim", "POST", "/api/inbox/urls", {"url": "https://www.swissmilk.ch/de/rezepte-kochideen/rezepte/LM_kim/x/"})
    s.call("url: the same by another child", "Lou", "POST", "/api/inbox/urls", {"url": "https://www.swissmilk.ch/de/rezepte-kochideen/rezepte/LM_kim/y/"})
    s.call("url: process the child's", "Pat", "POST", f"/api/inbox/{(kim_url or {}).get('id', ABSENT)}/process")
    s.wait_item("url: the child's", "Pat", kim_url or {"id": ABSENT})

    # scans
    def scan(step, who, files, field="files"):
        body, content_type = multipart({}, files, field=field)
        added = s.call(step, who, "POST", "/api/inbox/scans", body, content_type=content_type)
        if isinstance(added, dict) and "id" in added and added.get("status") == "processing":
            s.wait_item(step, who, added)
        return added

    png = lambda n=0: ("scan.png", picture(600 + n, 400, "PNG"), "image/png")
    scan("scan: two pictures", "Pat", [png(), ("b.jpg", picture(300, 300), "image/jpeg")])
    scan_kim = scan("scan: by a child", "Kim", [png(1)])
    scan("scan: all kinds", "Pat", [("a.gif", picture(100, 100, "GIF"), "image/gif"), ("b.webp", picture(100, 100, "WEBP"), "image/webp"), ("c.heic", c_heic(), "image/heic"), ("d.heif", c_heic(), "image/heif")])
    scan("scan: ten", "Pat", [png(i) for i in range(10)])
    scan("scan: eleven", "Pat", [png(i) for i in range(11)])
    scan("scan: a pdf", "Pat", [("x.pdf", b"%PDF-1.4", "application/pdf")])
    scan("scan: svg", "Pat", [("x.svg", b"<svg/>", "image/svg+xml")])
    scan("scan: bmp", "Pat", [("x.bmp", picture(50, 50, "BMP"), "image/bmp")])
    scan("scan: a picture and a pdf", "Pat", [png(), ("x.pdf", b"%PDF-1.4", "application/pdf")])
    scan("scan: type in capitals", "Pat", [("x.png", picture(50, 50, "PNG"), "IMAGE/PNG")])
    scan("scan: no type", "Pat", [("x.png", picture(50, 50, "PNG"), "")])
    scan("scan: garbage as a png", "Pat", [("x.png", b"garbage", "image/png")])
    scan("scan: nothing", "Pat", [])
    scan("scan: wrong field", "Pat", [png()], field="file")
    scan("scan: too big", "Pat", [("big.png", b"\0" * (25 * 1024 * 1024 + 1), "image/png")])
    scan("scan: together too big", "Pat", [("a.png", b"\0" * (13 * 1024 * 1024), "image/png"), ("b.png", b"\0" * (13 * 1024 * 1024), "image/png")])
    s.call("scan: not multipart", "Pat", "POST", "/api/inbox/scans", picture(100, 100), content_type="image/jpeg")
    body, content_type = multipart({}, [png()], field="files")
    s.call("scan: no login", None, "POST", "/api/inbox/scans", body, content_type=content_type)
    s.call("scan: kim's item", "Kim", "GET", f"/api/inbox/{(scan_kim or {}).get('id', ABSENT)}")
    s.call("scan: kim's attachment", "Kim", "GET", f"/api/inbox/{(scan_kim or {}).get('id', ABSENT)}/attachments/0")
    s.call("scan: kim's thumb", "Kim", "GET", f"/api/inbox/{(scan_kim or {}).get('id', ABSENT)}/attachments/0/thumb")

    # pasted texts
    for step, who, sent in (
        ("recipe text", "Pat", {"text": "Pizzateig\n\n500 g Mehl, 3 dl Wasser, 1 Hefe", "url": "https://www.facebook.com/x/posts/1"}),
        ("a child's text", "Kim", {"text": "Rösti: Kartoffeln raffeln und braten"}), ("unicode", "Pat", {"text": "  😀 Grüezi\nZwiebeln \u2028 anbraten  "}),
        ("long first line", "Pat", {"text": "x" * 300}), ("blank lines first", "Pat", {"text": "\n\n  \nErste Zeile\nzweite"}),
        ("20000", "Pat", {"text": "ä" * 20000}), ("20001", "Pat", {"text": "ä" * 20001}), ("empty", "Pat", {"text": ""}), ("blank", "Pat", {"text": "  \n "}),
        ("no text", "Pat", {}), ("bad url", "Pat", {"text": "x", "url": "javascript:x"}), ("empty url", "Pat", {"text": "Mit leerer URL", "url": ""}), ("null url", "Pat", {"text": "Mit null URL", "url": None}),
        ("long url", "Pat", {"text": "x", "url": "http://x.example/" + "a" * 1000}), ("url with a port", "Pat", {"text": "x", "url": "http://x.example:81/"}),
        ("url spaces", "Pat", {"text": "Mit Link", "url": "  https://example.org/x  "}),
    ):
        added = s.call(f"text: {step}", who, "POST", "/api/inbox/texts", sent)
        if isinstance(added, dict) and added.get("status") == "processing":
            done = s.wait_item(f"text: {step}", who, added)
    s.call("text: no login", None, "POST", "/api/inbox/texts", {"text": "x"})

    # saving drafts, discarding, processing again
    listing = s.call("inbox, everything", "Pat", "GET", "/api/inbox") or []
    drafts = [i for i in listing if i["status"] == "draft"]
    others = {i["status"]: i for i in listing}
    s.call("inbox: the failed one", "Pat", "GET", f"/api/inbox/{others['failed']['id']}") if "failed" in others else None
    if "waiting" in others:
        s.call("save: a waiting item", "Pat", "POST", "/api/recipes", {"title": "Aus Warteschlange", "servings": 2, "inbox_item_id": others["waiting"]["id"]})
    if "failed" in others:
        s.call("save: a failed item", "Pat", "POST", "/api/recipes", {"title": "Aus Fehler", "servings": 2, "inbox_item_id": others["failed"]["id"]})
    saved = []
    for n, item in enumerate(drafts[:6]):
        detail = s.call(f"draft {n}", "Pat", "GET", f"/api/inbox/{item['id']}") or {}
        draft = detail.get("draft") or {}
        sent = {
            "title": draft.get("title") or f"Entwurf {n}", "servings": draft.get("servings") or 2, "servings_unit": draft.get("servings_unit"),
            "prep_minutes": draft.get("prep_minutes"), "cook_minutes": draft.get("cook_minutes"), "steps": draft.get("steps") or [],
            "tags": draft.get("tags") or [], "categories": draft.get("categories") or [], "source_url": draft.get("source_url"), "language": draft.get("language"),
            "ingredients": [{k: i.get(k) for k in ("amount", "unit", "name", "note", "group") if i.get(k) is not None} for i in draft.get("ingredients") or []],
            "inbox_item_id": item["id"],
        }
        if n == 2 and sent["ingredients"]:
            # An ingredient renamed while checking
            sent["ingredients"][0]["name"] = "Umbenannt"
        saved.append(s.call(f"save: draft {n}", "Pat", "POST", "/api/recipes", sent))
        s.call(f"save: draft {n} again", "Pat", "POST", "/api/recipes", sent)
        s.call(f"item {n} after saving", "Pat", "GET", f"/api/inbox/{item['id']}")
        if isinstance(saved[-1], dict) and "id" in saved[-1]:
            s.call(f"recipe {n} from the inbox", "Kim", "GET", f"/api/recipes/{saved[-1]['id']}")
    s.call("process: a done item", "Pat", "POST", f"/api/inbox/{drafts[0]['id']}/process") if drafts else None
    if len(drafts) > 6:
        again = s.call("process: a draft again", "Pat", "POST", f"/api/inbox/{drafts[6]['id']}/process")
        s.wait_item("process: a draft again", "Pat", again or {"id": drafts[6]["id"]})
        s.call("discard: a draft", "Pat", "DELETE", f"/api/inbox/{drafts[6]['id']}")
        s.call("discard: again", "Pat", "DELETE", f"/api/inbox/{drafts[6]['id']}")
    s.call("discard: child", "Kim", "DELETE", f"/api/inbox/{(scan_kim or {}).get('id', ABSENT)}")
    s.call("discard: unknown", "Pat", "DELETE", f"/api/inbox/{ABSENT}")
    s.call("discard: scan", "Pat", "DELETE", f"/api/inbox/{(scan_kim or {}).get('id', ABSENT)}")
    s.call("discard: the 25 MiB mail", "Pat", "DELETE", f"/api/inbox/{ids['m8']}")
    s.call("discard: no login", None, "DELETE", f"/api/inbox/{ids['m1']}")
    s.call("discarded item's thumb", "Pat", "GET", f"/api/inbox/{(scan_kim or {}).get('id', ABSENT)}/attachments/0/thumb")
    s.call("inbox, at the end", "Pat", "GET", "/api/inbox")
    s.call("inbox count, at the end", "Pat", "GET", "/api/inbox/count")
    s.call("recipes, after the imports", "Pat", "GET", "/api/recipes")
    c["inbox"] = ids


def c_heic():
    out = io.BytesIO()
    Image.open(io.BytesIO(picture(200, 150))).save(out, "HEIF")
    return out.getvalue()


def part_swissmilk(s, c):
    def search(step, who, *have, mode="use_up"):
        query = "&".join([f"have={urllib.parse.quote(h)}" for h in have] + [f"mode={mode}"])
        return s.call(f"swissmilk: {step}", who, "GET", f"/api/use-up/swissmilk?{query}")

    found = search("search", "Pat", "Kartoffeln")
    search("again at once, too many searches", "Pat", "Kartoffeln")
    search("another person", "Sam", "Kartoffeln", "Rahm", mode="cook_now")
    search("a child", "Kim", "Kartoffeln", "Milch")
    search("a child outside", "Lou", "Zucker", mode="cook_now")
    search("no words", "Pat")
    search("blank words", "Pat", " ")
    search("too many words", "Sam", *[f"w{i}" for i in range(21)])
    time.sleep(5.5)  # one search per person in 5 seconds
    search("the site is down", "Sam", "Unerreichbar")
    s.call("swissmilk: bad mode", "Sam", "GET", "/api/use-up/swissmilk?have=a&mode=x")
    s.call("swissmilk: no login", None, "GET", "/api/use-up/swissmilk?have=a")
    photo = next((r["photo"] for r in found or [] if r.get("photo")), None)
    if photo:
        s.call("swissmilk photo", "Pat", "GET", photo)
        s.call("swissmilk photo, no login", None, "GET", photo)
    s.call("swissmilk photo: unknown key", "Pat", "GET", "/api/use-up/swissmilk/photo/0123456789abcdef")
    s.call("swissmilk photo: odd key", "Pat", "GET", "/api/use-up/swissmilk/photo/..%2F..%2Fx")
    time.sleep(5.2)
    search("after the pause", "Pat", "Kartoffeln")
    search("a recipe the family has", "Pat", "Kartoffeln", "Zwiebeln")


def part_ai(s, c):
    r1, r4 = c["r1"], c["r4"]
    s.call("ai status", "Kim", "GET", "/api/ai/status")
    s.call("ai status, no login", None, "GET", "/api/ai/status")
    s.call("ai usage, before", "Pat", "GET", "/api/ai/usage")
    s.call("ai usage, child", "Kim", "GET", "/api/ai/usage")
    s.call("ai usage, no login", None, "GET", "/api/ai/usage")
    s.call("translate: child", "Kim", "POST", f"/api/recipes/{r1['id']}/translate")
    s.call("translate: unknown", "Pat", "POST", f"/api/recipes/{ABSENT}/translate")
    s.call("translate: no login", None, "POST", f"/api/recipes/{r1['id']}/translate")
    s.call("translate", "Pat", "POST", f"/api/recipes/{r1['id']}/translate")
    s.call("translate again", "Pat", "POST", f"/api/recipes/{r1['id']}/translate")
    s.call("translate: unknown language", "Pat", "POST", f"/api/recipes/{r4['id']}/translate")
    s.call("translate: outside", "Pat" + OUTSIDE, "POST", f"/api/recipes/{c['r6']['id']}/translate")
    s.call("recipe, translated", "Kim", "GET", f"/api/recipes/{r1['id']}")
    s.call("update the translated recipe", "Pat", "PUT", f"/api/recipes/{r1['id']}", {"title": "Alplermagronen edited", "servings": 4, "language": "en", "tags": ["Pasta"], "ingredients": [{"name": "Macaroni", "amount": 400, "unit": "g"}]})
    s.call("categorize: left", "Pat", "GET", "/api/recipes/categorize")
    s.call("categorize: left, child", "Kim", "GET", "/api/recipes/categorize")
    s.call("categorize: left, no login", None, "GET", "/api/recipes/categorize")
    s.call("categorize: child", "Kim", "POST", "/api/recipes/categorize", {})
    s.call("categorize: unknown recipe", "Pat", "POST", "/api/recipes/categorize", {"recipe_id": ABSENT})
    s.call("categorize: sorted already", "Pat", "POST", "/api/recipes/categorize", {"recipe_id": r1["id"]})
    listing = s.call("categorize: look", "Pat", "GET", "/api/recipes") or []
    sorted_one = next((r for r in listing if isinstance(r, dict) and r.get("categories")), None)
    if sorted_one:
        s.call("categorize: really sorted already", "Pat", "POST", "/api/recipes/categorize", {"recipe_id": sorted_one["id"]})
    s.call("categorize: bad id", "Pat", "POST", "/api/recipes/categorize", {"recipe_id": "x"})
    s.call("categorize: no body", "Pat", "POST", "/api/recipes/categorize")
    s.call("categorize: unknown key", "Pat", "POST", "/api/recipes/categorize", {"x": 1})
    s.call("categorize: one", "Pat", "POST", "/api/recipes/categorize", {"recipe_id": r4["id"]})
    s.call("categorize: one again", "Pat", "POST", "/api/recipes/categorize", {"recipe_id": r4["id"]})
    fillers = [s.call(f"filler {i}", "Lou", "POST", "/api/recipes", {"title": f"Füller {i:02d}", "servings": 2, "tags": [f"f{i % 3}"], "ingredients": [{"name": f"Zutat {i}", "amount": i + 1, "unit": "g"}]}) for i in range(33)]
    s.call("categorize: left, many", "Pat", "GET", "/api/recipes/categorize")
    sam_calls = 0
    for filler in fillers:
        answer = s.call(f"categorize: filler {filler['id']} by Sam", "Sam", "POST", "/api/recipes/categorize", {"recipe_id": filler["id"]})
        sam_calls += 1
        if isinstance(answer, dict) and isinstance(answer.get("detail"), dict):
            break
    s.call("ai status, used up", "Sam", "GET", "/api/ai/status")
    s.call("ai status, Pat", "Pat", "GET", "/api/ai/status")
    s.call("translate: Sam, over the limit", "Sam", "POST", f"/api/recipes/{c['r6']['id']}/translate")
    s.call("categorize: the next batch", "Pat", "POST", "/api/recipes/categorize", {})
    s.call("categorize: nothing left", "Pat", "POST", "/api/recipes/categorize", {})
    s.call("ai usage", "Pat", "GET", "/api/ai/usage")
    s.call("recipes, categorized", "Pat", "GET", "/api/recipes?category=none")


def part_people(s, c, hub):
    """Rolf leaves the hub (his data waits, then goes) and comes back."""
    ids = c["ids"]
    s.call("rolf's stars", "Pat", "GET", f"/api/recipes/{c['r7']['id']}")
    hub.give_access([i for name, i in hub.ids.items() if name not in ("Noa", "Rolf")])
    users = s.call("users after Rolf left", "Pat", "GET", "/api/users")
    removed = s.call("removed users", "Pat", "GET", "/api/users/removed")
    s.call("removed users, child", "Kim", "GET", "/api/users/removed")
    rolf = next((u for u in removed or [] if u["name"] == "Rolf"), None)
    token, _ = hub.login("Rolf")
    s.tokens["Rolf2"] = token
    s.call("rolf's new login", "Rolf2", "GET", "/api/me")
    s.call("rolf's recipe still there", "Pat", "GET", f"/api/recipes/{c['r7']['id']}")
    if rolf:
        s.call("delete rolf's data: active user", "Pat", "DELETE", f"/api/users/{ids['Pat']}")
        s.call("delete rolf's data", "Pat", "DELETE", f"/api/users/{rolf['id']}")
        s.call("delete rolf's data again", "Pat", "DELETE", f"/api/users/{rolf['id']}")
    s.call("rolf's recipe, stars gone", "Pat", "GET", f"/api/recipes/{c['r7']['id']}")
    s.call("removed users after", "Pat", "GET", "/api/users/removed")
    hub.give_access(hub.with_access())
    s.call("users after Rolf came back", "Pat", "GET", "/api/users")
    s.call("rolf again", "Rolf2", "GET", "/api/me")
    # A language and a name changed in the hub
    hub.as_admin("PATCH", f"/api/people/{hub.ids['Lou']}", {"language": "de", "name": "Lou Müller"})
    s.call("users after Lou changed", "Pat", "GET", "/api/users")
    s.call("lou's new name", "Lou", "GET", "/api/me")
    hub.as_admin("PATCH", f"/api/people/{hub.ids['Lou']}", {"language": "en", "name": "Lou"})
    s.call("users after Lou changed back", "Pat", "GET", "/api/users")
    s.call("lou again", "Lou", "GET", "/api/me")
    return None


COERCED = {
    "settings patch: size as text", "settings patch: size as float", "settings patch: size as bool",
    "recipe create refused: servings text", "recipe create refused: minutes 5.0", "recipe create refused: steps null",
    "rate refused: text", "rate refused: 3.0", "rate refused: true", "favorite refused: text", "favorite refused: number",
    "shopping extra refused: amount null", "plan, timestamp", "entry patch: eaten as text", "entry patch: eaten as number", "entry patch: position as 2.0",
    "entry add refused: people text", "entry add refused: recipe as text", "photo upload: bmp", "photo upload: tiff",
}


def whole_session(base, tokens, hub, wire=False):
    s, c = part_recipes(base, tokens)
    part_plan(s, c)
    part_suggestions(s, c)
    part_shopping(s, c)
    part_inbox(s, c, wire)
    part_swissmilk(s, c)
    part_ai(s, c)
    part_people(s, c, hub)
    c["session"] = s
    return s.records, c


# --- reading everything, for the swap ---------------------------------------------------------------------------------


def read_everything(base, tokens):
    """Everything each reader may see, in a fixed order: for the swap, where the other backend must read the same."""
    s = Session(base, tokens)
    recipes, inbox, photos_seen, entries = set(), set(), {}, set()
    for who in READERS:
        s.call(f"me as {who}", who, "GET", "/api/me")
        s.call(f"settings as {who}", who, "GET", "/api/settings")
        for path in ("/api/users", "/api/users/removed", "/api/tags", "/api/units", "/api/bring", "/api/shopping", "/api/ai/status", "/api/ai/usage",
                     "/api/inbox", "/api/inbox/count", "/api/plan/history?weeks=52", "/api/recipes?category=none", "/api/ingredient-names?q=a",
                     "/api/use-up?have=Kartoffeln&mode=cook_now"):
            answer = s.call(f"{path} as {who}", who, "GET", path)
            for item in answer if isinstance(answer, list) else []:
                if isinstance(item, dict) and "kind" in item and "from_addr" in item:
                    inbox.add(item["id"])
        for tab in ("favorites", "long_ago", "new", "again"):
            s.call(f"suggestions {tab} as {who}", who, "GET", f"/api/suggestions?tab={tab}&limit=200")
        listing = s.call(f"recipes as {who}", who, "GET", "/api/recipes") or []
        recipes.update(r["id"] for r in listing if isinstance(r, dict))
        photos_seen.update(dict.fromkeys(PHOTO_NAME.findall(json.dumps(listing))))
    for who in ("Pat", "Kim"):
        for offset in range(-6, 4):
            monday = date.today() - timedelta(days=date.today().weekday()) + timedelta(days=7 * offset)
            answer = s.call(f"plan {offset} as {who}", who, "GET", f"/api/plan?start={monday.isoformat()}")
            entries.update(e["id"] for e in (answer or {}).get("entries", []))
    for who in READERS:
        for key in sorted(recipes):
            answer = s.call(f"recipe {key} as {who}", who, "GET", f"/api/recipes/{key}?people=3")
            photos_seen.update(dict.fromkeys(PHOTO_NAME.findall(json.dumps(answer))))
    for key in sorted(recipes):
        s.call(f"history of {key}", "Pat", "GET", f"/api/recipes/{key}/history")
        s.call(f"planned of {key}", "Pat", "GET", f"/api/recipes/{key}/planned")
    for who in ("Pat", "Kim", "Lou"):
        for key in sorted(inbox):
            detail = s.call(f"inbox {key} as {who}", who, "GET", f"/api/inbox/{key}")
            photos_seen.update(dict.fromkeys(PHOTO_NAME.findall(json.dumps(detail))))
            if who == "Pat" and isinstance(detail, dict):
                for index in range(len(detail.get("attachments", []))):
                    s.call(f"attachment {key}/{index}", who, "GET", f"/api/inbox/{key}/attachments/{index}")
                    s.call(f"thumb {key}/{index}", who, "GET", f"/api/inbox/{key}/attachments/{index}/thumb")
                s.call(f"raw {key}", who, "GET", f"/api/inbox/{key}/raw")
    for number, name in enumerate(photos_seen):
        # Named by the order they came in: the files' names are random
        s.call(f"photo {number}", None, "GET", f"/api/photos/{name}")
        s.call(f"card {number}", None, "GET", f"/api/photos/{name}?size=card")
    print(f"  {len(recipes)} recipes, {len(inbox)} inbox items, {len(entries)} plan entries, {len(photos_seen)} photos read by {len(READERS)} visitors")
    return s.records


# --- comparing ---------------------------------------------------------------------------------------------------


@dataclass
class Normaliser:
    """Makes one backend's answers comparable with the other's: photo names are numbered in the order they appear."""

    photos: dict

    def text(self, value):
        # The minute of a scan's name; the random boundary of a mail
        value = re.sub(r"Scan (\d\d\.\d\d\.\d{4}) \d\d:\d\d", r"Scan \1 <time>", value)
        value = re.sub(r"={10,}\d+==", "<boundary>", value)
        return PHOTO_NAME.sub(lambda m: self.photos.setdefault(m.group(0), f"<photo{len(self.photos) + 1}.jpg>"), value)

    def value(self, value):
        if isinstance(value, dict):
            return {k: self.value(v) for k, v in value.items()}
        if isinstance(value, list):
            return [self.value(v) for v in value]
        if isinstance(value, str):
            if m := TIME.match(value):
                return f"<time.{len(m.group(1)) - 1}>" if m.group(1) else "<time>"
            return self.text(value)
        return value

    def record(self, record):
        out = {"status": record["status"], "headers": {k: self.text(v) for k, v in record["headers"].items()}}
        # Each file was written by its own backend
        for name in ("etag", "last-modified"):
            if name in out["headers"]:
                out["headers"][name] = "<present>"
        if "picture" in record:
            out["picture"] = record["picture"]
            out["headers"]["content-length"] = "<bytes of a picture>"
        body = record.get("body")
        if record["status"] == 422 and isinstance(body, dict) and isinstance(body.get("detail"), list):
            # Request validation: where and what kind of failure, and the codes the page reads (Value error, <code>), not the wording
            out["errors"] = [list(x) for x in sorted({
                (json.dumps((e.get("loc") or [])[:2]), (re.search(r"Value error, (\w+)", str(e.get("msg", ""))) or [None, None])[1])
                for e in body["detail"]
            }, key=str)]
            out["keys"] = sorted(body)
        elif "body" in record:
            out["body"] = self.value(body)
        return out


def normalised(records, allowed=()):
    """step -> its comparable answer. An allowed difference numbers its photos for itself: they may be more on one side."""
    kept = Normaliser({})
    out = {}
    for record in records:
        assert record["step"] not in out, f"two steps are called {record['step']}"
        n = Normaliser(dict(kept.photos)) if record["step"] in allowed else kept
        out[record["step"]] = n.record(record)
    return out


def differences(a, b, path=""):
    """Paths where a and b differ (types count: 1 is not 1.0, and 0 is not False); a picture's size may differ by 1 px, its colours a little."""
    if isinstance(a, dict) and isinstance(b, dict):
        found = []
        for key in sorted(set(a) | set(b)):
            if key not in a:
                found.append(f"{path}/{key}: only Go has it: {b[key]!r}")
            elif key not in b:
                found.append(f"{path}/{key}: only Python has it: {a[key]!r}")
            else:
                found += differences(a[key], b[key], f"{path}/{key}")
        return found
    if isinstance(a, list) and isinstance(b, list):
        if len(a) != len(b):
            return [f"{path}: {len(a)} entries != {len(b)}"]
        return [d for i, (x, y) in enumerate(zip(a, b)) for d in differences(x, y, f"{path}/{i}")]
    if isinstance(a, (int, float)) and isinstance(b, (int, float)) and not isinstance(a, bool) and not isinstance(b, bool) and a == b and type(a) is not type(b):
        NUMBER_FORMAT.append(path)  # 4.0 on Python's side, 4 on Go's: the same number
        return []
    tolerance = 1 if path.startswith("/picture/size/") else 12 if path.startswith("/picture/corners/") else 0
    if tolerance and isinstance(a, int) and isinstance(b, int) and abs(a - b) <= tolerance:
        return []
    return [] if type(a) is type(b) and a == b else [f"{path}: {a!r} != {b!r}"]


NUMBER_FORMAT: list = []


@dataclass
class Allowed:
    """A difference the Go backend has on purpose: exactly these two answers at this step, nothing else."""

    reason: str
    python: Callable[[dict], bool]
    go: Callable[[dict, dict], bool]  # the answer, and all of Go's by step


def error(status, code):
    return lambda answer, _=None: answer["status"] == status and answer.get("body") == {"detail": code}


def status_is(status):
    return lambda answer, _=None: answer["status"] == status


# The answers that differ on purpose (spec "Deliberate differences"); filled in as the check finds them
ALLOWED: dict[str, Allowed] = {}


# Each difference that is allowed is named by the exact text of the difference (a full match), the exact steps, the mode
# of the comparison and a kind: a (listed in the spec), b (harmless, listed too) or c (a bug in Go). A rule that names
# steps and is not met at one of them is a failure (the difference is gone, or was never there).
@dataclass
class Known:
    difference: str
    steps: tuple
    mode: str
    kind: str
    why: str


KNOWN: list = [
    # --- the session (spec "Deliberate differences": requests and answers, photos)
    Known(r"/headers/allow: 'GET' != 'GET, HEAD'", ("wrong method", "photo: post"), "session", "b", "Allow of a photo lists HEAD too"),
    Known(r"another outcome: Python 422 invalid: body\.1 / Go 403 csrf", ("csrf before the body",), "session", "b", "CSRF is checked before the body is read"),
    Known(r"another outcome: Python 422 invalid: body\.1 / Go 401 not_logged_in", ("login before the body",), "session", "b", "login is checked before the body is read"),
    Known(r"/errors/0/0: '\[\"body\", 1\]' != '\[\"body\"\]'", ("settings patch: no JSON", "recipe create refused: no JSON", "entry add: no JSON"), "session", "a",
          "422 for a broken JSON names ['body'] (the place only, never the code)"),
    Known(r"/errors/0/0: '\[\"body\", \"servings\"\]' != '\[\"body\"\]'", ("recipe create refused: NaN", "recipe create refused: huge number"), "session", "a",
          "422 for NaN or 1e999 names ['body'] (the place only, never the code)"),
    Known(r"another outcome: Python 400 There was an error parsing the body / Go 422 invalid: body", ("recipe create refused: bad UTF-8",), "session", "b", "a body that is not UTF-8"),
    Known(r"/body: 4 entries != 12", ("recipes: double q",), "session", "b", "a repeated query key: the first value (Python: the last)"),
    Known(r"/body/(factor|people|ingredients/\d/scaled_amount): .*", ("recipe read: people twice",), "session", "b", "a repeated query key: the first value (Python: the last)"),
    Known(r"another outcome: Python 422 invalid: query\.people / Go 200", ("recipe read: people empty",), "session", "b", "an empty query value counts as not given"),
    Known(r"another outcome: Python 422 invalid: query\.size / Go 200", ("photo: size empty",), "session", "b", "an empty query value counts as not given"),
    Known(r"another outcome: Python 422 invalid: query\.start / Go 200", ("plan, empty start",), "session", "b", "an empty query value counts as not given"),
    Known(r"another outcome: Python 422 invalid: query\.before / Go 200", ("history: before empty",), "session", "b", "an empty query value counts as not given"),
    Known(r"another outcome: Python 422 invalid: query\.slot / Go 200", ("suggestions refused: empty slot",), "session", "b", "an empty query value counts as not given"),
    Known(r"another outcome: Python 500 / Go 422 invalid: path\.recipe_id", ("recipe read: huge",), "session", "b", "a recipe id beyond 64 bits: Python 500"),
    Known(r"another outcome: Python 500 / Go 200", ("plan, year 9999",), "session", "b", "a week past year 9999: Python 500"),
    Known(r"another outcome: Python 307 / Go 404 Not Found", ("recipe read: trailing slash", "recipes: trailing slash"), "session", "b", "a trailing slash is 404"),
    Known(r"/picture/corners/\d/\d: \d+ != \d+", ("photo file: cmyk", "photo card: cmyk"), "session", "a", "CMYK photos are converted with libvips' CMYK profile"),
    Known(r"another outcome: Python 405 / Go 200", ("photo file: HEAD",), "session", "b", "HEAD of a photo is answered"),
    Known(r"/body/detail: 'Not Found' != 'photo_not_found'", ("photo: traversal",), "session", "b", "unknown photo name: photo_not_found"),
    Known(r"/body/detail: 'Not Found' != 'not_found'", ("swissmilk photo: odd key",), "session", "b", "unknown swissmilk photo key: not_found"),
    Known(r"/body: .*", ("photo: range",), "session", "a", "photo bytes differ (libvips)"),
    Known(r"/headers/content-range: 'bytes 0-9/\d+' != 'bytes 0-9/\d+'", ("photo: range",), "session", "a", "photo bytes differ (libvips): the total differs"),
    Known(r"/headers/content-type: only Python has it: 'application/json'",
          ("recipe delete", "entry delete", "entry delete: outside", "discard: a draft", "discard: scan", "discard: the 25 MiB mail", "delete rolf's data"), "session", "b",
          "Python adds a Content-Type to an answer without a body"),
    Known(r"another outcome: Python 200 / Go 422 invalid: query\.weeks", ("history: weeks 2.0",), "session", "a", "strict types: 2.0 for an integer"),
    Known(r"another outcome: Python 200 / Go 422 invalid: body\.replace", ("shopping start refused: replace as text",), "session", "a", "strict types: text for a bool"),
    Known(r"another outcome: Python 200 / Go 422 invalid: body\.ticked", ("shopping: tick, bad body",), "session", "a", "strict types: text for a bool"),
    Known(r"another outcome: Python 200 / Go 422 invalid: body\.buy", ("shopping: buy text",), "session", "a", "strict types: text for a bool"),
    # --- changes after the swap
    Known(r"/body/detail/minutes: \d+ != \d+", ("swap: categorize",), "changes after the swap", "b", "minutes of ai_limit are counted from each run's own time"),
    # --- strict types: what Python coerces or takes and Go does not (they run last)
    Known(r"another outcome: Python 200 / Go 422 invalid: body\.family_size", ("settings patch: size as text", "settings patch: size as bool"), "strict types", "a", "strict types"),
    Known(r"another outcome: Python 200 / Go 422 invalid: body", ("settings patch: size as float", "rate refused: 3.0"), "strict types", "a", "strict types: 4.0 for an integer"),
    Known(r"another outcome: Python 201 / Go 422 invalid: body\.servings", ("recipe create refused: servings text",), "strict types", "a", "strict types"),
    Known(r"another outcome: Python 201 / Go 422 invalid: body", ("recipe create refused: minutes 5.0",), "strict types", "a", "strict types: 5.0 for an integer"),
    Known(r"another outcome: Python 422 invalid: body\.steps / Go 201", ("recipe create refused: steps null",), "strict types", "b", "null for a list counts as empty"),
    Known(r"another outcome: Python 200 / Go 422 invalid: body\.stars", ("rate refused: text", "rate refused: true"), "strict types", "a", "strict types"),
    Known(r"another outcome: Python 200 / Go 422 invalid: body\.favorite", ("favorite refused: text", "favorite refused: number"), "strict types", "a", "strict types"),
    Known(r"another outcome: Python 200 / Go 400 photo_unreadable", ("photo upload: bmp", "photo upload: tiff"), "strict types", "b", "BMP and TIFF photos are refused"),
    Known(r"another outcome: Python 200 / Go 422 invalid: query\.start", ("plan, timestamp",), "strict types", "a", "dates only as YYYY-MM-DD (spec: dates are accepted only as YYYY-MM-DD)"),
    Known(r"another outcome: Python 201 / Go 422 invalid: body\.people", ("entry add refused: people text",), "strict types", "a", "strict types"),
    Known(r"another outcome: Python 201 / Go 422 invalid: body\.recipe_id", ("entry add refused: recipe as text",), "strict types", "a", "strict types"),
    Known(r"another outcome: Python 404 entry_not_found / Go 422 invalid: body\.eaten", ("entry patch: eaten as text", "entry patch: eaten as number"), "strict types", "a", "strict types"),
    Known(r"another outcome: Python 404 entry_not_found / Go 422 invalid: body", ("entry patch: position as 2.0",), "strict types", "a", "strict types: 2.0 for an integer"),
    Known(r"another outcome: Python 422 invalid: body\.amount / Go 200", ("shopping extra refused: amount null",), "strict types", "b", "null for an optional number counts as not given"),
]
HITS: set = set()
FOUND_KNOWN: dict = {}


def classify(d, step, what):
    for number, rule in enumerate(KNOWN):
        if rule.mode == what and step in rule.steps and re.fullmatch(rule.difference, d, re.S):
            HITS.add((number, step))
            return rule.kind, rule.why
    return None


def unmet_rules(what):
    return [f"{rule.why}: not met at {step!r}" for number, rule in enumerate(KNOWN) if rule.mode == what
            for step in rule.steps if (number, step) not in HITS]


def bad_422s(records):
    """Where Go's 422 has a detail that is no list, or repeats what was sent: texts of three letters or more, numbers of three digits."""
    found = []
    for record in records:
        if record["status"] == 422:
            body = record.get("body")
            if not isinstance(body, dict) or not isinstance(body.get("detail"), list):
                found.append(f"{record['step']}: its detail is no list")
            sent = re.findall(r'"([^"]{3,})"(?!\s*:)', record.get("sent", "")) + re.findall(r"(?<![\d.])\d{3,}(?![\d.])", record.get("sent", ""))
            for value in sent:
                if re.search(rf"(?<!\w){re.escape(value)}(?!\w)", record.get("answer", "")):
                    found.append(f"{record['step']}: repeats {value!r}")
    return found


def outcome(answer):
    body = answer.get("body")
    detail = body.get("detail") if isinstance(body, dict) else None
    if answer.get("errors"):
        detail = "invalid: " + ", ".join(sorted({".".join(map(str, json.loads(loc))) or "body" for loc, _ in answer["errors"]}))
    return f"{answer['status']}" + (f" {detail}" if isinstance(detail, str) else "")


def compare(python, go, what="session"):
    """Prints how the two runs of the session differ; returns how often. Differences found are grouped: the same one at many steps counts once."""
    FOUND_KNOWN.clear()
    a, b = normalised(python, ALLOWED), normalised(go, ALLOWED)
    found, allowed, steps_of = 0, {}, {}
    for step in a:
        if step not in b:
            steps_of.setdefault("a step only Python took", []).append(step)
            found += 1
            continue
        if (rule := ALLOWED.get(step)) and rule.python(a[step]) and rule.go(b[step], b):
            allowed[rule.reason] = allowed.get(rule.reason, 0) + 1
            continue
        if a[step]["status"] != b[step]["status"]:
            # Another outcome: the rest of the answer is not worth comparing
            here = [f"another outcome: Python {outcome(a[step])} / Go {outcome(b[step])}"]
        else:
            here = differences(a[step], b[step])
        if not here and step in ALLOWED:
            here = ["no difference any more, but one is listed in ALLOWED"]
        for d in here:
            steps_of.setdefault(d, []).append(step)
        found += len(here)
    for step in b:
        if step not in a:
            steps_of.setdefault("a step only Go took", []).append(step)
            found += 1
    unknown = 0
    for d, steps in steps_of.items():
        left = []
        for step in steps:
            if k := classify(d, step, what):
                FOUND_KNOWN.setdefault(k, set()).add(step)
            else:
                left.append(step)
        if left:
            unknown += 1
            print(f"DIFFERENCE {d}  (Python vs Go)\n    at {len(left)} step(s): {'; '.join(left) if os.environ.get('DISCOVER') else '; '.join(left[:12])}{'' if os.environ.get('DISCOVER') or len(left) <= 12 else ' ...'}")
    for (kind, why), steps in sorted(FOUND_KNOWN.items()):
        print(f"  ({kind}) {why}: {len(steps)} step(s): {'; '.join(sorted(steps)[:6])}{' ...' if len(steps) > 6 else ''}")
    for missing in unmet_rules(what):
        print(f"DIFFERENCE a named difference did not happen: {missing}")
        unknown += 1
    for fault in bad_422s(go):
        print(f"FAULT of Go in a 422: {fault}")
        unknown += 1
    found = unknown + sum(len(s) for (k, _), s in FOUND_KNOWN.items() if k == "c")
    for reason, count in allowed.items():
        print(f"  allowed ({count}x): {reason}")
    print(f"  the same number written 4.0 by Python and 4 by Go: {len(NUMBER_FORMAT)} value(s)")
    if unknown := set(ALLOWED) - set(a):
        print(f"DIFFERENCE listed in ALLOWED, but no such step: {sorted(unknown)}")
        found += len(unknown)
    plain = [(x, y) for x, y in zip(python, go) if x.get("plain") and y.get("plain") and x["step"] == y["step"] and x["status"] == y["status"]]
    other_bytes = [x["step"] for x, y in plain if x["sha256"] != y["sha256"] and x["step"] not in ALLOWED and "picture" not in x and not differences(a[x["step"]], b[x["step"]])]
    print(f"{what}: {len(a)} answers compared, {found} difference(s); {len(plain)} answers without times or photo names, {len(other_bytes)} of them with other bytes for the same value"
          + (f": {'; '.join(other_bytes[:8])}" if other_bytes else ""))
    return found


def compare_exactly(author, reader, names):
    """Two readings of the same data: all the same, ids, times and the files' bytes included."""
    found = 0
    if [r["step"] for r in author] != [r["step"] for r in reader]:
        print(f"DIFFERENCE {names}: other things or files were found")
        found += 1
    by_step = {r["step"]: r for r in reader}
    for record in author:
        other = by_step.get(record["step"])
        if other is None:
            continue
        a, b = (json.loads(json.dumps({k: v for k, v in r.items() if k in ("status", "headers", "body", "picture", "sha256")})) for r in (record, other))
        # Each server words its ETags and dates its own way; JSON may be spaced otherwise
        for side in (a, b):
            for name in ("etag", "last-modified"):
                if name in side["headers"]:
                    side["headers"][name] = "<present>"
            if "picture" not in side and isinstance(side.get("body"), (dict, list)):
                side.pop("sha256", None)
        if "picture" in a:  # the very same file: the bytes must be the same
            pass
        for d in differences(a, b):
            print(f"DIFFERENCE {names}, {record['step']}: {d}")
            found += 1
    print(f"{names}: {len(author)} answers compared, {found} difference(s)")
    return found


# --- databases and files ---------------------------------------------------------------------------------------------


def stored(data):
    """Every table's rows as they are in the file (the type of each value too), with times by their form, photo names
    numbered and secrets by their form."""
    names = Normaliser({})
    with sqlite3.connect(f"file:{data / 'meals.db'}?mode=ro", uri=True) as db:
        now = datetime.now(timezone.utc).replace(tzinfo=None)
        out = {}
        for (table,) in db.execute("SELECT name FROM sqlite_master WHERE type = 'table' AND name NOT LIKE 'sqlite_%' ORDER BY name").fetchall():
            columns = [r[1] for r in db.execute(f'PRAGMA table_info("{table}")')]
            select = ", ".join(f'"{c}", typeof("{c}")' for c in columns)
            order = "rowid"
            if table in ("ratings", "favorites", "shopping_meals", "shopping_choices"):
                order = ", ".join(f'"{c}"' for c in columns[:2])
            rows = []
            for row in db.execute(f'SELECT {select} FROM "{table}" ORDER BY {order}'):
                cells = {}
                for i, column in enumerate(columns):
                    value, kind = row[2 * i], row[2 * i + 1]
                    if isinstance(value, str) and STORED_TIME.match(value):
                        moment = datetime.fromisoformat(value)
                        value = "<a time of this check>" if timedelta(0) <= now - moment < timedelta(hours=3) else value
                    elif isinstance(value, str):
                        value = names.text(value)
                        if column == "message_id" and re.fullmatch(r"<[\w.@-]+>", value) and ("@scan.invalid" in value or "@text.invalid" in value):
                            value = "<made here>"
                    elif column == "expires_at" and isinstance(value, float):
                        value = f"<in {round((value - time.time()) / 600) * 10} minutes>"
                    elif isinstance(value, bytes):
                        value = f"<{len(value)} bytes>"
                    cells[column] = [kind, value]
                if table == "inbox_items" and cells.get("message_id", [0, 0])[1] == "<made here>" and "size" in cells:
                    # A mail the app builds (a scan, a pasted text) is built by each backend: its size differs a little
                    cells["size"] = [cells["size"][0], "<made here>"]
                rows.append(cells)
            out[table] = rows
        return out


def files_of(data):
    """The data folder's files: pictures by what they show (their names are random), mails by their parts, others by their bytes."""
    import email
    import email.policy

    out = {}
    for path in sorted(p for p in data.rglob("*") if p.is_file() and not p.name.startswith("meals.db")):
        relative = str(path.relative_to(data))
        raw = path.read_bytes()
        if PHOTO_NAME.fullmatch(path.name):
            out.setdefault(f"{path.parent.relative_to(data)}/<photos>", []).append(look_of(raw))
        elif path.suffix == ".eml":
            message = email.message_from_bytes(raw, policy=email.policy.default)
            # A text part of a mail made here: Python's is a newline, Go's is empty
            parts = [(p.get_content_type(), p.get_filename(), hashlib.sha256((p.get_payload(decode=True) or b"").strip() if p.get_content_type() == "text/plain" and not p.get_filename() and "@example.org" not in str(message["Message-ID"]) else (p.get_payload(decode=True) or b"")).hexdigest()) for p in message.walk() if not p.is_multipart()]
            out[relative] = {"subject": re.sub(r"(Scan [\d.]+) \d\d:\d\d", r"\1 <time>", str(message["Subject"])), "from": str(message["From"]), "to": str(message["To"]), "parts": parts,
                             "size": len(raw) if "@example.org" in str(message["Message-ID"]) else "<made here>"}
        elif path.suffix == ".jpg":
            out[relative] = look_of(raw)
        else:
            out[relative] = hashlib.sha256(raw).hexdigest()
    for key in out:
        if key.endswith("/<photos>"):
            out[key] = sorted(out[key], key=json.dumps)
    return out


# What differs in the databases and files on purpose: reason -> {path pattern: (Python's, Go's)}
STORED: dict[str, dict] = {}


def compare_stored(python, go, what, swapped=False):
    a, b = {"db": stored(python), "files": files_of(python)}, {"db": stored(go), "files": files_of(go)}
    found, seen = [], Counter()
    for path, x, y in ((d.split(": ", 1)[0], d.split(": ", 1)[1] if ": " in d else "", "") for d in differences(a, b)):
        here = (path, x)
        for reason, rules in STORED.items():
            if any(re.fullmatch(pattern, path) for pattern in rules):
                seen[reason] += 1
                break
        else:
            found.append(here)
    grouped = Counter(re.sub(r"/\d+/", "/N/", p) + ": " + x[:150] for p, x in found)
    for line, count in grouped.items():
        print(f"DIFFERENCE in the {what}: {line}  ({count}x)")
    for reason in STORED:
        print(f"  on purpose ({seen[reason]}x): {reason}")
    rows = sum(len(r) for r in a["db"].values())
    print(f"{what}: {rows} rows in {len(a['db'])} tables and {len(a['files'])} files compared, {len(found)} difference(s)")
    return len(found)


def requests_to(state, ip):
    """What a backend asked of other servers: method, host and path, and the headers that say something."""
    keep = ("user-agent", "accept", "accept-encoding", "content-type", "authorization", "x-bring-api-key", "x-bring-client", "x-bring-application",
            "x-bring-country", "x-bring-user-uuid", "x-bring-public-user-uuid")
    def header(k, v):
        # Python sends the ü of its User-Agent as one byte (latin-1), Go as UTF-8 (two); each has its own HTTP client's name
        if k == "user-agent" and (v.startswith("Mozilla/5.0 (Men") or v.startswith(("Python-urllib", "Go-http-client"))):
            return "<user agent>"
        # Python's client asks for no encoding, Go's for gzip
        return "<encoding>" if k == "accept-encoding" and v in ("identity", "gzip") else v

    def body(text):
        # JSON may be written otherwise (spaces, \u escapes), the same value is the same request
        def look(value):
            # A picture sent to the AI: re-encoded by each backend, so what it shows is compared
            if isinstance(value, dict):
                return {k: look(v) for k, v in value.items()}
            if isinstance(value, list):
                return [look(v) for v in value]
            if isinstance(value, str) and value.startswith("data:image/"):
                shown = look_of(base64.b64decode(value.split(",", 1)[1]))
                return f"<picture {shown['format']} {shown['size']}>"
            return value

        try:
            return json.dumps(look(json.loads(text)), sort_keys=True, ensure_ascii=False)
        except ValueError:
            return text

    return sorted(
        json.dumps({"method": r["method"], "host": r["host"], "path": r["path"], "headers": {k: header(k, v) for k, v in r["headers"].items() if k in keep}, "body": body(r["body"])}, sort_keys=True)
        for r in asked(state) if r["client"] == ip and r["host"] != TEAM)


def compare_requests(state, python_ip, go_ip, what):
    a, b = Counter(requests_to(state, python_ip)), Counter(requests_to(state, go_ip))
    only_python = [json.loads(r) for r in sorted(a - b)]
    only_go = [json.loads(r) for r in sorted(b - a)]
    found = 0
    for mine in only_python:
        key = (mine["method"], mine["host"], mine["path"])
        other = next((x for x in only_go if (x["method"], x["host"], x["path"]) == key), None)
        found += 1
        if other is None:
            print(f"DIFFERENCE in the requests ({what}): only Python asked {key}")
            continue
        only_go.remove(other)
        def body(r):
            try:
                return json.loads(r["body"])
            except ValueError:
                return r["body"]
        def cut(x, y):
            if isinstance(x, dict) and isinstance(y, dict) and x.keys() == y.keys():
                pairs = {k: cut(x[k], y[k]) for k in x}
                return {k: v[0] for k, v in pairs.items()}, {k: v[1] for k, v in pairs.items()}
            if isinstance(x, list) and isinstance(y, list) and len(x) == len(y):
                pairs = [cut(i, j) for i, j in zip(x, y)]
                return [v[0] for v in pairs], [v[1] for v in pairs]
            if isinstance(x, str) and isinstance(y, str) and x != y and len(x) > 120:
                at = next((i for i, (m, n) in enumerate(zip(x, y)) if m != n), min(len(x), len(y)))
                return f"...{x[max(0, at - 40):at + 60]!r}", f"...{y[max(0, at - 40):at + 60]!r}"
            return x, y

        left, right = cut({**mine, "body": body(mine)}, {**other, "body": body(other)})
        parts = differences(left, right, "")
        print(f"DIFFERENCE in the requests ({what}) {key}: " + "; ".join(x[:300] for x in parts[:6]))
    for rest in only_go:
        found += 1
        print(f"DIFFERENCE in the requests ({what}): only Go asked {(rest['method'], rest['host'], rest['path'])}")
    print(f"{what}: {sum(a.values())} requests of Python and {sum(b.values())} of Go to other servers compared, {found} difference(s)")
    return found


class Covered:
    """The routes and refusal codes seen so far, kept in the state folder from mode to mode."""

    def __init__(self, state):
        self.path = state / "covered.json"
        seen = json.loads(self.path.read_text()) if self.path.exists() else {"routes": [[], []], "codes": [[], []]}
        # Per backend (0 Python, 1 Go): what each of them answered
        self.routes, self.codes = [set(x) for x in seen["routes"]], [set(x) for x in seen["codes"]]
        paths = json.loads((ROOT / "frontend/openapi.json").read_text())["paths"]
        self.all_routes = {f"{method.upper()} {path}" for path, methods in paths.items() for method in methods} | {"GET /health"}
        refusal = re.compile(r'(?:api_error\([^"]*|NotFound\(|Refused\(|super\(\).__init__\(|BringFailed\(|ValueError\()"([a-z][a-z_0-9]+)"')
        self.all_codes = {code for file in (ROOT / "backend/app").glob("*.py") for code in refusal.findall(file.read_text())} - {"sent"}  # "sent" is a field of the send answer, caught by the pattern
        # What the HTTP layer answers for the Bring! codes, which are named in bring.py and sent on by the routes
        self.all_codes -= {"bring_failed_x"}

    def note(self, records, who):
        fixed_first = sorted(self.all_routes, key=lambda route: route.count("{"))
        for record in records:
            for route in fixed_first:
                if re.fullmatch(re.sub(r"\{\w+\}", "[^/]+", route), f"{record['method'].replace('HEAD', 'GET')} {record['path']}"):
                    self.routes[who].add(route)
                    break
            body = record.get("body")
            detail = body.get("detail") if isinstance(body, dict) else None
            if isinstance(detail, dict):
                detail = detail.get("code")
            if isinstance(detail, str):
                self.codes[who].add(detail)
            # What the importer ends in is an item's error
            if isinstance(body, dict) and isinstance(body.get("error"), str):
                self.codes[who].add(body["error"])
            if isinstance(body, dict) and isinstance(body.get("detail"), list):
                for error in body["detail"]:
                    message = re.search(r"Value error, (\w+)", str(error.get("msg", "")))
                    if message:
                        self.codes[who].add(message.group(1))
        self.path.write_text(json.dumps({"routes": [sorted(x) for x in self.routes], "codes": [sorted(x) for x in self.codes]}))

    def missing(self):
        """What not both backends answered (each is listed with the one that lacks it)."""
        routes = self.routes[0] & self.routes[1]
        codes = self.codes[0] & self.codes[1]
        gaps = sorted(self.all_routes - routes), sorted(self.all_codes - codes)
        for kind, gap_list, seen in (("route", gaps[0], self.routes), ("refusal", gaps[1], self.codes)):
            for gap in gap_list:
                lacking = [name for name, got in zip(("Python", "Go"), seen) if gap not in got]
                print(f"NOT MET ({kind}): {gap} (not by {' and '.join(lacking)})")
        print(f"{len(self.all_routes & routes)} of {len(self.all_routes)} routes and "
              f"{len(self.all_codes & codes)} of {len(self.all_codes)} refusal codes met by both backends")
        return len(gaps[0]) + len(gaps[1])


# --- the other modes -------------------------------------------------------------------------------------------------


def swap_changes(base, tokens, hub, label):
    """The same changes against each backend on the other's data: an answer or a row that differs is a backend that doesn't read what the other wrote."""
    s = Session(base, tokens)
    recipes = s.call("swap: recipes", "Pat", "GET", "/api/recipes") or []
    first = next(r for r in recipes if r["title"].startswith(("Älpler", "Alpler")))
    detail = s.call("swap: a recipe", "Sam", "GET", f"/api/recipes/{first['id']}")
    s.call("swap: rate", "Sam", "PUT", f"/api/recipes/{first['id']}/rating", {"stars": 4})
    s.call("swap: favorite", "Lou", "PUT", f"/api/recipes/{first['id']}/favorite", {"favorite": True})
    updated = {k: v for k, v in (detail or {}).items() if k in ("title", "servings", "servings_unit", "prep_minutes", "cook_minutes", "steps", "tags", "categories", "notes", "source_url", "language")}
    updated["ingredients"] = [{k: v for k, v in i.items() if k in ("group", "amount", "unit", "name", "note") and v is not None} for i in (detail or {}).get("ingredients", [])]
    s.call("swap: update", "Pat", "PUT", f"/api/recipes/{first['id']}", {**updated, "notes": "Nach dem Tausch"})
    s.call("swap: new recipe", "Kim", "POST", "/api/recipes", {"title": "Nach dem Tausch", "servings": 3, "tags": ["Neu"], "categories": ["main"], "ingredients": [{"name": "Reis", "amount": 250, "unit": "g"}]})
    body, content_type = multipart({}, [("x.jpg", rotated_jpeg(900, 600), "image/jpeg")])
    s.call("swap: photo", "Pat", "POST", f"/api/recipes/{first['id']}/photo", body, content_type=content_type)
    today = date.today()
    s.call("swap: plan", "Pat", "POST", "/api/plan/entries", {"date": (today + timedelta(days=4)).isoformat(), "slot": "dinner", "recipe_id": first["id"]})
    s.call("swap: note", "Pat", "POST", "/api/plan/entries", {"date": (today + timedelta(days=4)).isoformat(), "slot": "lunch", "note": "Nach dem Tausch"})
    shopping = (s.call("swap: shopping", "Pat", "GET", "/api/shopping") or {}).get("list")
    if shopping:
        s.call("swap: extra", "Pat", "POST", "/api/shopping/extras", {"name": "Tausch", "amount": "1"})
        key = (shopping.get("lines") or [{"key": "x"}])[0]["key"]
        s.call("swap: line", "Pat", "PUT", "/api/shopping/lines", {"key": key, "buy": False})
        s.call("swap: after", "Pat", "GET", "/api/shopping")
    else:
        s.call("swap: start a list", "Pat", "POST", "/api/shopping", {"week_start": (today - timedelta(days=today.weekday())).isoformat()})
    inbox = s.call("swap: inbox", "Pat", "GET", "/api/inbox") or []
    if inbox:
        s.call("swap: process again", "Pat", "POST", f"/api/inbox/{inbox[0]['id']}/process")
        s.wait_item("swap: process again", "Pat", inbox[0])
    s.call("swap: text", "Pat", "POST", "/api/inbox/texts", {"text": "Nach dem Tausch: 200 g Reis"})
    s.call("swap: bring", "Pat", "GET", "/api/bring")
    s.call("swap: bring login", "Pat", "POST", "/api/bring/login", {"email": "swap@example.org", "password": "x"})
    s.call("swap: translate", "Pat", "POST", f"/api/recipes/{first['id']}/translate")
    s.call("swap: categorize", "Pat", "POST", "/api/recipes/categorize", {})
    s.call("swap: usage", "Pat", "GET", "/api/ai/usage")
    s.call("swap: users", "Pat", "GET", "/api/users")
    s.call("swap: settings", "Pat", "PATCH", "/api/settings", {"family_size": 5, "staples": ["Salz", "Zucker"]})
    return s.records


def part_wire(s, c, hub):
    """Bring! and the AI as in production, against the stand-in: their HTTP clients' requests and every way they fail."""
    s.call("wire: ai status", "Pat", "GET", "/api/ai/status")
    s.call("wire: bring login, refused", "Pat", "POST", "/api/bring/login", {"email": "pat@example.org", "password": "wrong"})
    s.call("wire: bring login", "Pat", "POST", "/api/bring/login", {"email": "pat@example.org", "password": "geheim"})
    s.call("wire: bring lists", "Pat", "GET", "/api/bring/lists")
    s.call("wire: bring choose", "Pat", "PUT", "/api/bring/list", {"uuid": "wire-home"})
    s.call("wire: bring choose, unknown", "Pat", "PUT", "/api/bring/list", {"uuid": "nope"})
    recipe = s.call("wire: a recipe", "Pat", "POST", "/api/recipes", {"title": "Wire", "servings": 2, "ingredients": [{"name": "Reis", "amount": 200, "unit": "g"}, {"name": "Äpfel", "amount": 2, "unit": "piece", "note": "rot"}]})
    monday = c["monday"] + timedelta(days=7)  # a list can be started for a week to come
    s.call("wire: plan", "Pat", "POST", "/api/plan/entries", {"date": monday.isoformat(), "slot": "dinner", "recipe_id": recipe["id"]})
    s.call("wire: week starts on Monday", "Pat", "PATCH", "/api/settings", {"week_start": 0})
    s.call("wire: start", "Pat", "POST", "/api/shopping", {"week_start": monday.isoformat(), "replace": True})
    state = (s.call("wire: read", "Pat", "GET", "/api/shopping") or {}).get("list") or {}
    specs = {line["key"]: f"{line['key']} 1x" for line in state.get("lines", [])}
    s.call("wire: send", "Pat", "POST", "/api/shopping/send", {"version": state.get("version", "x"), "specs": specs})
    s.call("wire: start again", "Pat", "POST", "/api/shopping", {"week_start": monday.isoformat()})
    s.call("wire: a failing item", "Pat", "POST", "/api/shopping/extras", {"name": "FAIL"})
    state = (s.call("wire: read, failing", "Pat", "GET", "/api/shopping") or {}).get("list") or {}
    s.call("wire: send, fails", "Pat", "POST", "/api/shopping/send", {"version": state.get("version", "x"), "specs": {}})
    s.call("wire: choose, the list that is gone", "Pat", "PUT", "/api/bring/list", {"uuid": "wire-work"})
    s.call("wire: send, list gone", "Pat", "POST", "/api/shopping/send", {"version": state.get("version", "x"), "specs": {}})
    s.call("wire: bring login, short session", "Pat", "POST", "/api/bring/login", {"email": "short@example.org", "password": "geheim"})
    s.call("wire: bring lists, renewed", "Pat", "GET", "/api/bring/lists")
    s.call("wire: bring login, revoked", "Pat", "POST", "/api/bring/login", {"email": "revoked@example.org", "password": "geheim"})
    s.call("wire: bring lists, expired", "Pat", "GET", "/api/bring/lists")
    s.call("wire: bring login, down", "Pat", "POST", "/api/bring/login", {"email": "down@example.org", "password": "geheim"})
    s.call("wire: bring logout", "Pat", "DELETE", "/api/bring")
    for step, text in (("recipe", "Pizza: 500 g Mehl, 3 dl Wasser"), ("broken answer", "KAPUTT bitte"), ("server error", "SERVER bitte"), ("unicode", "Züri-Geschnetzeltes 😀: 400 g Kalbfleisch")):
        added = s.call(f"wire: ai text, {step}", "Pat", "POST", "/api/inbox/texts", {"text": text})
        if isinstance(added, dict) and "id" in added:
            s.wait_item(f"wire: ai text, {step}", "Pat", added)
    for step, link in (("a recipe page", f"{WEB}/text"), ("a page of pictures", f"{WEB}/none")):
        added = s.call(f"wire: ai url, {step}", "Pat", "POST", "/api/inbox/urls", {"url": link})
        if isinstance(added, dict) and "id" in added:
            s.wait_item(f"wire: ai url, {step}", "Pat", added)
    body, content_type = multipart({}, [("a.png", picture(2400, 1800, "PNG"), "image/png"), ("b.jpg", picture(300, 200), "image/jpeg"), ("c.gif", picture(100, 100, "GIF"), "image/gif")], field="files")
    added = s.call("wire: ai scan", "Pat", "POST", "/api/inbox/scans", body, content_type=content_type)
    if isinstance(added, dict) and "id" in added:
        s.wait_item("wire: ai scan", "Pat", added)
    other = s.call("wire: a german recipe", "Pat", "POST", "/api/recipes", {"title": "Rösti", "servings": 2, "language": "de", "steps": ["Raffeln."], "tags": ["Kartoffel"], "ingredients": [{"name": "Kartoffeln", "amount": 500, "unit": "g", "note": "festkochend"}]})
    s.call("wire: translate", "Pat", "POST", f"/api/recipes/{other['id']}/translate")
    s.call("wire: categorize", "Pat", "POST", "/api/recipes/categorize", {})
    s.call("wire: ai status, after", "Pat", "GET", "/api/ai/status")
    s.call("wire: ai usage", "Pat", "GET", "/api/ai/usage")
    s.call("wire: translate, broken", "Pat", "POST", "/api/recipes", {"title": "KAPUTT", "servings": 1, "language": "de"})
    broken = s.call("wire: a recipe the AI breaks on", "Pat", "POST", "/api/recipes", {"title": "SERVER", "servings": 1, "language": "de"})
    s.call("wire: translate, server error", "Pat", "POST", f"/api/recipes/{broken['id']}/translate")
    s.call("wire: categorize, server error", "Pat", "POST", "/api/recipes/categorize", {"recipe_id": broken["id"]})


def part_bare(s, c):
    """A backend with no mail secret and no AI: what it refuses."""
    s.call("bare: ai status", "Pat", "GET", "/api/ai/status")
    s.call("bare: inbound", None, "POST", "/api/inbound", a_mail(), headers={"X-Inbound-Secret": "x"}, content_type="message/rfc822")
    r = s.call("bare: recipe", "Pat", "POST", "/api/recipes", {"title": "Ohne KI", "servings": 2, "language": "de"})
    s.call("bare: translate", "Pat", "POST", f"/api/recipes/{r['id']}/translate")
    s.call("bare: categorize", "Pat", "POST", "/api/recipes/categorize", {})
    s.call("bare: categorize one", "Pat", "POST", "/api/recipes/categorize", {"recipe_id": r["id"]})
    s.call("bare: usage", "Pat", "GET", "/api/ai/usage")
    for step, text in (("text", "Pizza: 500 g Mehl"),):
        added = s.call(f"bare: {step}", "Pat", "POST", "/api/inbox/texts", {"text": text})
        if isinstance(added, dict) and "id" in added:
            s.wait_item(f"bare: {step}", "Pat", added)
    added = s.call("bare: a page with a recipe, translated", "Pat", "POST", "/api/inbox/urls", {"url": f"{WEB}/jsonld"})
    if isinstance(added, dict) and "id" in added:
        s.wait_item("bare: a page with a recipe, translated", "Pat", added)
    added = s.call("bare: a page without one", "Pat", "POST", "/api/inbox/urls", {"url": f"{WEB}/text"})
    if isinstance(added, dict) and "id" in added:
        s.wait_item("bare: a page without one", "Pat", added)
    s.call("bare: bring", "Pat", "GET", "/api/bring")
    s.call("bare: config", None, "GET", "/api/config")


def no_hub(base, tokens):
    s = Session(base, tokens)
    s.call("known login", "Pat", "GET", "/api/me")
    s.call("new login", "Sam2", "GET", "/api/me")
    s.call("new login outside", "Kim" + OUTSIDE, "GET", "/api/recipes")
    s.call("users", "Pat", "GET", "/api/users")
    s.call("removed users", "Pat", "GET", "/api/users/removed")
    s.call("no login at all", None, "GET", "/api/me")
    s.call("csrf before the hub", None, "POST", "/api/recipes", {"title": "x", "servings": 1}, headers={"Cookie": f"hub_session={tokens['Sam2']}"})
    s.call("an upload", "Sam2", "POST", "/api/recipes", {"title": "x", "servings": 1})
    s.call("health", None, "GET", "/health")
    s.call("config", None, "GET", "/api/config")
    s.call("hub", None, "GET", "/api/hub")
    s.call("photo", None, "GET", f"/api/photos/{'0' * 32}.jpg")
    return s.records


def main():
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument("mode", choices=("access", "internet", "warm", "session", "swapped", "wire", "bare", "no-hub", "hub", "load"))
    parser.add_argument("--state", required=True, type=Path, help="the folder kept between the modes")
    parser.add_argument("--hub")
    parser.add_argument("--python")
    parser.add_argument("--go")
    parser.add_argument("--python-data", type=Path)
    parser.add_argument("--go-data", type=Path)
    parser.add_argument("--python-ip")
    parser.add_argument("--go-ip")
    parser.add_argument("--target", help="load: the backend to measure")
    parser.add_argument("--pid", type=int, help="load: its process")
    parser.add_argument("--label", default="")
    parser.add_argument("--only", default="", help="load: one of mail, scan, photo (a fresh backend for each, so its memory is its own)")
    args = parser.parse_args()
    state = args.state
    if args.mode == "access":
        emails = [f"{name.lower()}@example.org" for name in FROM_OUTSIDE] + ["stranger@example.org"]
        (state / "cloudflare-tokens.json").write_text(json.dumps(make_access(state, emails)))
        return 0
    if args.mode == "internet":
        internet(state, 443, 80)
        return 0
    if args.mode in ("hub", "load"):
        return memory_mode(args)
    if args.mode == "warm":
        # A login the backends know a moment ago: the hub's answer is kept for a minute
        tokens = json.loads((state / "readings.json").read_text())["tokens"]
        for base in (args.python, args.go):
            request("GET", f"{base}/api/me", headers={"Authorization": f"Bearer {tokens['Pat']}"})
        return 0
    kept = state / "readings.json"
    covered = Covered(state)
    if args.mode == "session":
        hub = Hub(args.hub, state)
        tokens = hub.set_up()
        signed = json.loads((state / "cloudflare-tokens.json").read_text())
        tokens["Sam2"] = hub.login("Sam")[0]
        tokens |= {name + OUTSIDE: signed[f"{name.lower()}@example.org"] for name in FROM_OUTSIDE} | {"Stranger" + OUTSIDE: signed["stranger@example.org"]}
        runs, contexts = [], []
        for base in (args.python, args.go):
            records, context = whole_session(base, tokens, hub)
            runs.append(records)
            contexts.append(context)
            covered.note(records, len(runs) - 1)
        found = compare(*runs)
        found += compare_requests(state, args.python_ip, args.go_ip, "requests to other servers")
        readings = {}
        for name, base in (("python", args.python), ("go", args.go)):
            print(f"Reading everything from {name}:")
            readings[name] = read_everything(base, tokens)
        covered.note(readings["python"], 0)
        covered.note(readings["go"], 1)
        kept.write_text(json.dumps({"tokens": tokens, "ids": hub.ids, "tile": hub.tile, "python": readings["python"], "go": readings["go"],
                                    "later": [[{"bytes": base64.b64encode(x).decode()} if isinstance(x, bytes) else x for x in call] for call in contexts[0]["session"].later]}))
        found += compare(readings["python"], readings["go"], "reading")
        found += compare_stored(args.python_data, args.go_data, "databases and files")
        return DIFFERENT if found else 0
    before = json.loads(kept.read_text())
    tokens = before["tokens"]
    hub = Hub(args.hub, state)
    hub.ids, hub.tile = before["ids"], before["tile"]
    if args.mode == "swapped":
        found = compare_exactly(before["go"], read_everything(args.python, tokens), "Python on Go's data")
        found += compare_exactly(before["python"], read_everything(args.go, tokens), "Go on Python's data")
        runs = [swap_changes(base, tokens, hub, label) for base, label in ((args.python, "Python"), (args.go, "Go"))]
        for who, records in enumerate(runs):
            covered.note(records, who)
        found += compare(*runs, what="changes after the swap")
        found += compare_requests(state, args.python_ip, args.go_ip, "requests after the swap")
        found += compare_stored(args.python_data, args.go_data, "databases and files after the swap", swapped=True)
        # What Python coerces and keeps (and Go refuses) runs last: the data differ from here on, only the answers are compared
        strict = []
        for base in (args.python, args.go):
            s = Session(base, tokens)
            s.later = [tuple(base64.b64decode(x["bytes"]) if isinstance(x, dict) and set(x) == {"bytes"} else x for x in call) for call in before["later"]]
            s.run_later()
            strict.append(s.records)
        covered.note(strict[0], 0)
        covered.note(strict[1], 1)
        found += compare(*strict, what="strict types")
        return DIFFERENT if found else 0
    if args.mode in ("wire", "bare"):
        runs = []
        for base in (args.python, args.go):
            s, c = part_recipes(base, tokens) if False else (Session(base, tokens), {"monday": date.today() - timedelta(days=date.today().weekday())})
            (part_wire(s, c, hub) if args.mode == "wire" else part_bare(s, c))
            runs.append(s.records)
            covered.note(s.records, len(runs) - 1)
        found = compare(*runs, what=args.mode)
        if args.mode == "wire":
            found += compare_requests(state, args.python_ip, args.go_ip, "requests to Bring! and the AI")
        found += compare_stored(args.python_data, args.go_data, f"databases and files after {args.mode}")
        return DIFFERENT if found else 0
    runs = [no_hub(base, tokens) for base in (args.python, args.go)]
    for who, records in enumerate(runs):
        covered.note(records, who)
    found = compare(*runs, what="no hub")
    found += covered.missing()
    return DIFFERENT if found else 0


def status_of(pid):
    """VmRSS, RssAnon, RssFile, VmSwap and VmHWM (in MiB) from /proc/<pid>/status."""
    fields = {}
    for line in Path(f"/proc/{pid}/status").read_text().splitlines():
        name, _, rest = line.partition(":")
        if name in ("VmRSS", "RssAnon", "RssFile", "VmSwap", "VmHWM"):
            fields[name] = int(rest.split()[0]) / 1024
    return fields


def rollup(pid):
    """smaps_rollup: what the process holds as anonymous memory, in files, shared and swapped (MiB)."""
    fields = {}
    try:
        for line in Path(f"/proc/{pid}/smaps_rollup").read_text().splitlines():
            name, _, rest = line.partition(":")
            if name in ("Anonymous", "Rss", "Pss_File", "Shared_Clean", "Swap"):
                fields[name] = int(rest.split()[0]) / 1024
    except OSError:
        return ""
    return "; smaps_rollup: " + ", ".join(f"{k} {v:.1f}" for k, v in fields.items())


def say(when, fields, pid=None):
    own = fields["RssAnon"] + fields["VmSwap"]
    total = fields["VmRSS"] + fields["VmSwap"]
    print(f"  {when:<34} {total:7.1f} MiB in all, {own:7.1f} MiB its own (not mapped files), {fields['VmHWM']:7.1f} MiB at most so far{rollup(pid) if pid else ''}", flush=True)


class Watch:
    """The most memory used while it runs (sampled every 20 ms): in all, and its own."""

    def __init__(self, pid):
        self.pid, self.most, self.most_own, self.stop = pid, 0.0, 0.0, False

    def __enter__(self):
        def sample():
            while not self.stop:
                try:
                    f = status_of(self.pid)
                except OSError:
                    return
                self.most = max(self.most, f["VmRSS"] + f["VmSwap"])
                self.most_own = max(self.most_own, f["RssAnon"] + f["VmSwap"])
                time.sleep(0.02)

        self.thread = threading.Thread(target=sample, daemon=True)
        self.thread.start()
        return self

    def __exit__(self, *exc):
        self.stop = True
        self.thread.join()


def big_pictures(folder):
    """Invented pictures: noise over a gradient, about as large a file and as much work as a camera's."""
    folder.mkdir(parents=True, exist_ok=True)
    if (folder / "done").exists():
        return
    def noisy(width, height, seed):
        noise = Image.effect_noise((width, height), 40 + seed)
        return Image.merge("RGB", (noise, Image.linear_gradient("L").resize((width, height)), noise.transpose(Image.Transpose.ROTATE_180)))
    for i in range(10):
        noisy(4000, 3000, i).save(folder / f"scan-{i}.jpg", quality=55)
    for i in range(3):
        noisy(3000, 2000, 20 + i).save(folder / f"mail-{i}.jpg", quality=80)
    # 48 MP, about 20 MB: the quality is tuned until it is
    image = noisy(8000, 6000, 30)
    for quality in (40, 30, 22, 15, 10):
        image.save(folder / "photo.heic", "HEIF", quality=quality)
        if (folder / "photo.heic").stat().st_size < 21_000_000:
            break
    (folder / "done").write_text("")


def memory_mode(args):
    state = args.state
    if args.mode == "hub":
        tokens = Hub(args.hub, state).set_up()
        (state / "tokens.json").write_text(json.dumps(tokens))
        return 0
    tokens = json.loads((state / "tokens.json").read_text())
    pictures = state / "pictures"
    big_pictures(pictures)
    pid, base = args.pid, args.target
    s = Session(base, tokens)
    s.call("login", "Pat", "GET", "/api/me")
    print(f"{args.label}")
    time.sleep(10)
    say("at rest (10 s after the start)", status_of(pid), pid)
    resets = Path(f"/proc/{pid}/clear_refs")

    def reset():
        try:
            resets.write_text("5")
        except OSError:
            pass

    def step(title, action):
        reset()
        with Watch(pid) as watch:
            began = time.time()
            action()
            took = time.time() - began
        say(f"{title}: right after ({took:.1f} s)", status_of(pid), pid)
        print(f"  {title}: the most while it ran: {watch.most:7.1f} MiB in all, {watch.most_own:7.1f} MiB its own")
        time.sleep(30)
        say(f"{title}: 30 s later", status_of(pid), pid)

    def mail():
        raw = a_mail(subject="Gross", text="Das Rezept steht im Bild", message_id="<memory@example.org>",
                     images=[(f"{i}.jpg", (pictures / f"mail-{i}.jpg").read_bytes()) for i in range(3)])
        size = 25 * 1024 * 1024 - 100 * 1024
        # Padded to just under 25 MiB with a long text part (the mail's encoding makes it larger than the text)
        images = [(f"{i}.jpg", (pictures / f"mail-{i}.jpg").read_bytes()) for i in range(3)]

        def built(length):
            return a_mail(subject="Gross", text="Das Rezept steht im Bild\n" + ("x" * 75 + "\n") * (length // 76), message_id="<memory@example.org>", images=images)

        length = size
        for _ in range(4):
            raw = built(length)
            length = max(0, int(length * (size - len(built(0))) / max(1, len(raw) - len(built(0)))))
        raw = built(length)
        print(f"  (the mail is {len(raw) / 1024 / 1024:.2f} MiB)")
        answer = s.call("inbound", None, "POST", "/api/inbound", raw, headers={"X-Inbound-Secret": SECRET}, content_type="message/rfc822")
        assert isinstance(answer, dict) and answer.get("status") == "stored", answer
        started = s.call("process", "Pat", "POST", f"/api/inbox/{answer['id']}/process")
        done = s.wait_item("mail", "Pat", started, timeout=300)
        print(f"  (the mail ended as: {done.get('status')} {done.get('error')})")

    def scan():
        files = [(f"{i}.jpg", (pictures / f"scan-{i}.jpg").read_bytes(), "image/jpeg") for i in range(10)]
        print(f"  (the scan is {sum(len(f[1]) for f in files) / 1024 / 1024:.2f} MiB)")
        body, content_type = multipart({}, files, field="files")
        added = s.call("scan", "Pat", "POST", "/api/inbox/scans", body, content_type=content_type)
        assert isinstance(added, dict) and "id" in added, added
        done = s.wait_item("scan", "Pat", added, timeout=300)
        print(f"  (the scan ended as: {done.get('status')} {done.get('error')})")

    recipe = s.call("recipe", "Pat", "POST", "/api/recipes", {"title": "Foto", "servings": 2})

    def photo():
        data = (pictures / "photo.heic").read_bytes()
        print(f"  (the photo is {len(data) / 1000000:.1f} MB)")
        body, content_type = multipart({}, [("IMG_1.HEIC", data, "image/heic")])
        answer = s.call("photo", "Pat", "POST", f"/api/recipes/{recipe['id']}/photo", body, content_type=content_type)
        assert s.records[-1]["status"] == 200, answer

    for name, title, action in (("mail", "a 25 MiB recipe mail", mail), ("scan", "a scan of 10 pictures", scan), ("photo", "a 48 MP HEIC photo", photo)):
        if args.only in ("", name):
            step(title, action)
    return 0


if __name__ == "__main__":
    sys.exit(main())
