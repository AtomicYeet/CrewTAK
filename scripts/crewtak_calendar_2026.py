#!/usr/bin/env python3
"""Build internal/crewtak/schedule/history2026_data.go from an .ics export of
the department's "APS Work Schedule" Google Calendar.

Usage:
    python3 scripts/crewtak_calendar_2026.py APS_Work_Schedule.ics \
        > internal/crewtak/schedule/history2026_data.go

Rules (same idea as Todd's Apps Script, tightened):
  * Only 2026 events that start no later than the export time (DTSTAMP).
  * The title must name one person on the force list (last name as a word;
    "Prince" is a misspelling of Printz) and say OT, Force/Forced or Held.
  * Hours: a number before hr/hrs/hour/hours in the title, otherwise the
    event's length (an all-day event is 24 h per day).
  * Force/Forced -> OT Forced. Held -> SOG A22 (under 4 h Hold, else OT Forced).
    Anything else -> OT (voluntary).
  * The date is the 07:00-07:00 workday (America/Chicago) the event starts in.
"""
import re
import sys
from datetime import date, datetime, timedelta, timezone
from zoneinfo import ZoneInfo

STATION = ZoneInfo("America/Chicago")
YEAR = 2026

# key, label, last name, work email (from Todd's Force List sheet)
PEOPLE = [
    ("malueg", "FF Malueg", "Malueg", "mmalueg@atwairport.com"),
    ("rickert", "FF Rickert", "Rickert", "arickert@atwairport.com"),
    ("helbing", "Capt Helbing", "Helbing", "nhelbing@atwairport.com"),
    ("francis", "FF Francis", "Francis", "jfrancis@atwairport.com"),
    ("printz", "FF Printz", "Printz", "mprintz@atwairport.com"),
    ("barden", "FF Barden", "Barden", "dbarden@atwairport.com"),
    ("mullard", "FF Mullard", "Mullard", "mmullard@atwairport.com"),
    ("gomez", "Capt Gomez", "Gomez", "jgomez-alvarez@atwairport.com"),
    ("wells", "Capt Wells", "Wells", "swells@atwairport.com"),
]
ALIASES = {"prince": "printz"}

HOURS_RE = re.compile(r"(\d+(?:\.\d+)?)\s*(?:hrs|hr|hours|hour)\b", re.I)
OT_RE = re.compile(r"\bot\b|forc|\bheld\b", re.I)


def unfold(text):
    return re.sub(r"\r?\n[ \t]", "", text).replace("\r\n", "\n")


def parse_events(text):
    events, stamp = [], None
    for block in unfold(text).split("BEGIN:VEVENT")[1:]:
        block = block.split("END:VEVENT")[0]
        ev = {}
        for line in block.strip().split("\n"):
            if ":" not in line:
                continue
            k, v = line.split(":", 1)
            name, _, params = k.partition(";")
            if name not in ev:
                ev[name] = (params, v)
        events.append(ev)
        if "DTSTAMP" in ev:
            s = datetime.strptime(ev["DTSTAMP"][1], "%Y%m%dT%H%M%SZ").replace(tzinfo=timezone.utc)
            stamp = max(stamp, s) if stamp else s
    return events, stamp


def when(prop):
    params, v = prop
    if "VALUE=DATE" in params:
        return date(int(v[:4]), int(v[4:6]), int(v[6:8])), None
    if v.endswith("Z"):
        dt = datetime.strptime(v, "%Y%m%dT%H%M%SZ").replace(tzinfo=timezone.utc)
    else:
        tz = re.search(r"TZID=([^;]+)", params)
        dt = datetime.strptime(v, "%Y%m%dT%H%M%S").replace(tzinfo=ZoneInfo(tz.group(1)) if tz else STATION)
    return dt.astimezone(STATION).date(), dt


def classify(ev, export_time):
    title = ev.get("SUMMARY", ("", ""))[1].strip()
    if ev.get("STATUS", ("", ""))[1] == "CANCELLED" or "RRULE" in ev or "DTSTART" not in ev:
        return None
    if not OT_RE.search(title):
        return None
    words = set(re.findall(r"[a-z]+", title.lower()))
    keys = {p[0] for p in PEOPLE if p[2].lower() in words} | {v for k, v in ALIASES.items() if k in words}
    if len(keys) != 1:
        return None
    day, start = when(ev["DTSTART"])
    if day.year != YEAR:
        return None
    if start is not None:
        if start > export_time:
            return None
    elif datetime(day.year, day.month, day.day, tzinfo=STATION) > export_time:
        return None
    m = HOURS_RE.search(title)
    if m:
        minutes = round(float(m.group(1)) * 60)
    else:
        end = when(ev["DTEND"]) if "DTEND" in ev else None
        if start is None:
            days = (end[0] - day).days if end else 1
            minutes = max(days, 1) * 24 * 60
        else:
            minutes = round((end[1] - start).total_seconds() / 60) if end else 24 * 60
    if start is not None and start.astimezone(STATION).hour < 7:
        day -= timedelta(days=1)  # workdays run 07:00-07:00
        if day.year != YEAR:
            return None
    low = title.lower()
    if "forc" in low:
        kind = "OT_FORCED"
    elif re.search(r"\bheld\b", low):
        kind = "HOLD" if minutes < 4 * 60 else "OT_FORCED"
    else:
        kind = "OT"
    return {
        "key": keys.pop(),
        "date": day.isoformat(),
        "start": start.astimezone(STATION).strftime("%H:%M") if start else "",
        "minutes": minutes,
        "kind": kind,
        "title": " ".join(title.split())[:150],
    }


def go_str(s):
    return '"' + s.replace("\\", "\\\\").replace('"', '\\"') + '"'


def main():
    text = open(sys.argv[1], encoding="utf-8").read()
    events, stamp = parse_events(text)
    rows = [r for r in (classify(e, stamp) for e in events) if r]
    rows.sort(key=lambda r: (r["date"], r["start"], r["key"], r["title"]))
    out = [
        "// Code generated by scripts/crewtak_calendar_2026.py from the \"APS Work Schedule\"",
        f"// Google Calendar export of {stamp.astimezone(STATION):%Y-%m-%d %H:%M} station time. Do not edit by hand.",
        "",
        "package schedule",
        "",
        f'const calendar2026Exported = "{stamp.astimezone(STATION):%Y-%m-%d}"',
        "",
        "var calendar2026People = []calendarPerson{",
    ]
    for key, label, last, email in PEOPLE:
        out.append(f"\t{{Key: {go_str(key)}, Label: {go_str(label)}, LastName: {go_str(last)}, Email: {go_str(email)}}},")
    out += ["}", "", "// calendar2026Entries are every OT, OT Forced and Hold event in 2026 up to the export.",
            "var calendar2026Entries = []calendarEntry{"]
    for r in rows:
        out.append(
            f"\t{{Key: {go_str(r['key'])}, WorkDate: {go_str(r['date'])}, StartTime: {go_str(r['start'])}, "
            f"Minutes: {r['minutes']}, Kind: {go_str(r['kind'])}, Title: {go_str(r['title'])}}},"
        )
    out.append("}")
    print("\n".join(out))


if __name__ == "__main__":
    main()
