"""A stand-in for Prowlarr's Torznab address of Nyaa: one release SeaDex lists
and one it does not list, whatever is asked for, and a film when a film is
asked for. Each comes with a real torrent file, of nothing worth loading."""

import hashlib
import http.server
import urllib.parse

SERIES = [
    (
        "[PMR] Frieren Beyond Journey's End (BD Remux 1080p AVC FLAC AAC) [Dual Audio]",
        1961373,
        5070,
    ),
    ("[Nobody] Frieren Beyond Journey's End S01 (1080p)", 1, 5070),
]
FILM = [("A.Silent.Voice.2016.1080p.BluRay.Opus2.0.H.265-LYS1TH3A", 1686117, 2000)]


def torrent(name):
    name = name.encode()
    pieces = hashlib.sha1(name).digest()  # what a torrent file holds
    info = b"d6:lengthi1e4:name%d:%s12:piece lengthi16384e6:pieces20:%se" % (
        len(name),
        name,
        pieces,
    )
    return b"d8:announce23:http://127.0.0.1:1/none4:info" + info + b"e"


class Handler(http.server.BaseHTTPRequestHandler):
    def answer(self, body, kind):
        self.send_response(200)
        self.send_header("Content-Type", kind)
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def do_GET(self):
        path = urllib.parse.urlparse(self.path)
        ask = urllib.parse.parse_qs(path.query)
        if path.path.endswith("/download"):
            self.answer(
                torrent("release-" + ask["link"][0]), "application/x-bittorrent"
            )
            return
        host = self.headers.get("Host")
        film = "voice" in ask.get("q", [""])[0].lower()
        rows = "".join(
            f"<item><title>{title}</title><guid>https://nyaa.si/view/{n}</guid>"
            f"<comments>https://nyaa.si/view/{n}</comments><size>1000000000</size>"
            "<pubDate>Mon, 01 Dec 2025 00:00:00 +0000</pubDate>"
            f'<enclosure url="http://{host}/1/download?link={n}" length="1000000000" type="application/x-bittorrent"/>'
            f'<torznab:attr name="category" value="{cat}"/><torznab:attr name="seeders" value="10"/></item>'
            for title, n, cat in (FILM if film else SERIES)
        )
        body = (
            '<?xml version="1.0"?><rss version="2.0" xmlns:torznab="http://torznab.com/schemas/2015/feed">'
            f"<channel><title>nyaa</title>{rows}</channel></rss>"
        )
        self.answer(body.encode(), "application/rss+xml")


http.server.ThreadingHTTPServer(("", 9696), Handler).serve_forever()
