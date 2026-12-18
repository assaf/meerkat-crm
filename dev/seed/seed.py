"""Fill the dev stage with made-up data. Safe to run again.

Runs inside the compose network (`make stage-seed`); standard library only.
"""
import base64
import datetime
import http.cookiejar
import json
import os
import time
import urllib.error
import urllib.request

USER = os.environ["STAGE_USER"]
PASSWORD = os.environ["STAGE_PASSWORD"]
MEERKAT = "http://meerkat:8080/api/v1"
BAIKAL = "http://baikal/dav.php"
TODAY = datetime.date.today()

opener = urllib.request.build_opener(
    urllib.request.HTTPCookieProcessor(http.cookiejar.CookieJar())
)


def api(method, path, body=None):
    request = urllib.request.Request(
        MEERKAT + path,
        data=None if body is None else json.dumps(body).encode(),
        method=method,
        headers={"Content-Type": "application/json"},
    )
    try:
        with opener.open(request, timeout=30) as response:
            return response.status, json.loads(response.read() or "null")
    except urllib.error.HTTPError as error:
        return error.code, error.read().decode()


def must(method, path, body=None):
    status, result = api(method, path, body)
    if status >= 300:
        raise SystemExit(f"{method} {path} failed with {status}: {result}")
    return result


def dav_put(path, content_type, body):
    token = base64.b64encode(f"{USER}:{PASSWORD}".encode()).decode()
    request = urllib.request.Request(
        f"{BAIKAL}/{path}",
        data=body.replace("\n", "\r\n").encode(),
        method="PUT",
        headers={"Content-Type": content_type, "Authorization": f"Basic {token}"},
    )
    urllib.request.urlopen(request, timeout=30).close()


def seed_baikal():
    for uid, first, last in (("stage-card-1", "Berta", "Baikal"), ("stage-card-2", "Bruno", "Baikal")):
        dav_put(
            f"addressbooks/{USER}/default/{uid}.vcf",
            "text/vcard; charset=utf-8",
            f"""BEGIN:VCARD
VERSION:3.0
UID:{uid}
FN:{first} {last}
N:{last};{first};;;
EMAIL:{first.lower()}@example.com
END:VCARD
""",
        )
    day = (TODAY - datetime.timedelta(days=3)).strftime("%Y%m%d")
    dav_put(
        f"calendars/{USER}/default/stage-event-1.ics",
        "text/calendar; charset=utf-8",
        f"""BEGIN:VCALENDAR
VERSION:2.0
PRODID:-//meerkat//dev-stage//EN
BEGIN:VEVENT
UID:stage-event-1
DTSTAMP:{day}T100000Z
DTSTART:{day}T100000Z
DTEND:{day}T110000Z
SUMMARY:Coffee with Berta Baikal
END:VEVENT
END:VCALENDAR
""",
    )


def seed_meerkat():
    # Fails harmlessly once the user exists. The first user becomes admin.
    registration = api("POST", "/register", {"username": USER, "email": f"{USER}@stage.test", "password": PASSWORD})
    status, result = api("POST", "/login", {"identifier": USER, "password": PASSWORD})
    if status >= 300:
        raise SystemExit(f"login failed with {status}: {result}\nregistration said: {registration}")

    if must("GET", "/contacts?limit=1")["total"] == 0:
        soon = TODAY + datetime.timedelta(days=5)
        for contact in (
            {"firstname": "Mira", "lastname": "Meerkat", "email": "mira@example.com",
             "birthday": f"1990-{soon:%m-%d}", "circles": ["Friends"]},
            {"firstname": "Milo", "lastname": "Meerkat", "phone": "+49 30 1234567", "circles": ["Work"]},
        ):
            must("POST", "/contacts", contact)

    if api("GET", "/carddav/connection")[0] == 404:
        # First run only: writing these again would undo later edits and deletions.
        seed_baikal()
        must("PUT", "/carddav/connection", {
            "base_url": f"{BAIKAL}/",
            "address_book_path": f"/dav.php/addressbooks/{USER}/default/",
            "address_book_name": "Stage contacts",
            "username": USER,
            "password": PASSWORD,
            "direction": "two_way",
        })

    calendars = must("GET", "/calendars")
    if isinstance(calendars, dict):
        calendars = next((v for v in calendars.values() if isinstance(v, list)), [])
    if not calendars:
        calendars = [must("POST", "/calendars", {
            "name": "Stage calendar",
            "url": f"{BAIKAL}/calendars/{USER}/default/",
            "username": USER,
            "password": PASSWORD,
        })]


def sync_contacts():
    status, result = api("POST", "/carddav/connection/sync")
    if status not in (202, 409):
        raise SystemExit(f"contact sync did not start: {status} {result}")
    for _ in range(60):
        time.sleep(1)
        connection = must("GET", "/carddav/connection")
        if not connection["sync_running"]:
            break
    else:
        raise SystemExit("contact sync is still running after 60 seconds")
    if connection["last_sync_status"] != "success":
        raise SystemExit(f"contact sync failed: {connection}")
    print("contact sync:", json.dumps(connection.get("last_sync_stats")))


if __name__ == "__main__":
    seed_meerkat()
    sync_contacts()
    print("seeded")
