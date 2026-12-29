import re
import urllib.parse


def coverage(patterns, text):
    return sum(bool(re.search(pat, text, re.I)) for pat in patterns)


def matches(patterns, url, text, site=None):
    try:
        u = urllib.parse.urlsplit(url)
        if not u.hostname or u.scheme not in ("https", "http"):
            return False
        if site and not (u.hostname == site or u.hostname.endswith("." + site)):
            return False
    except ValueError:
        return False
    text = " ".join(text.split())[:650]
    if len(text) < 40 or re.search(
        "请进行安全验证|访问验证|403 forbidden|verify you are human|just a moment\\.\\.\\.",
        text,
        re.I,
    ):
        return False
    return coverage(patterns, text) == len(patterns)
