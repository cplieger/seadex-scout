"""A stand-in for Prowlarr's Torznab address of Nyaa: one release SeaDex lists
and one it does not list, whatever is asked for."""

import http.server

ITEMS = [
    ("[PMR] Frieren Beyond Journey's End (BD Remux 1080p AVC FLAC AAC) [Dual Audio]", 1961373),
    ("[Nobody] Frieren Beyond Journey's End S01 (1080p)", 1),
]


class Handler(http.server.BaseHTTPRequestHandler):
    def do_GET(self):
        host = self.headers.get("Host")
        rows = "".join(
            f"<item><title>{title}</title><guid>https://nyaa.si/view/{n}</guid>"
            f"<comments>https://nyaa.si/view/{n}</comments><size>1000000000</size>"
            "<pubDate>Mon, 01 Dec 2025 00:00:00 +0000</pubDate>"
            f'<enclosure url="http://{host}/1/download?link={n}" length="1000000000" type="application/x-bittorrent"/>'
            '<torznab:attr name="category" value="5070"/><torznab:attr name="seeders" value="10"/></item>'
            for title, n in ITEMS
        )
        body = (
            '<?xml version="1.0"?><rss version="2.0" xmlns:torznab="http://torznab.com/schemas/2015/feed">'
            f"<channel><title>nyaa</title>{rows}</channel></rss>"
        ).encode()
        self.send_response(200)
        self.send_header("Content-Type", "application/rss+xml")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)


http.server.ThreadingHTTPServer(("", 9696), Handler).serve_forever()
