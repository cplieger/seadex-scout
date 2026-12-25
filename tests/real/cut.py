"""Stands in front of a library server and passes everything on. Only the
answer to "fetch this release" never comes back: the line is cut after the
server has done it."""

import http.client
import http.server
import sys

HOST, PORT = sys.argv[1], int(sys.argv[2])


class Handler(http.server.BaseHTTPRequestHandler):
    def do_GET(self):
        self.pass_on(None)

    def do_POST(self):
        self.pass_on(self.rfile.read(int(self.headers.get("Content-Length", 0))))

    def pass_on(self, body):
        server = http.client.HTTPConnection(HOST, PORT, timeout=300)
        kept = {k: v for k, v in self.headers.items() if k.lower() not in ("host", "accept-encoding", "connection")}
        server.request(self.command, self.path, body, kept)
        got = server.getresponse()
        data = got.read()
        if self.command == "POST" and self.path.split("?")[0].endswith("/release"):
            print("cut", got.status, flush=True)
            self.close_connection = True
            self.connection.close()
            return
        self.send_response(got.status)
        for name in ("Content-Type", "Location"):
            if got.getheader(name):
                self.send_header(name, got.getheader(name))
        self.send_header("Content-Length", str(len(data)))
        self.end_headers()
        self.wfile.write(data)


http.server.ThreadingHTTPServer(("", PORT), Handler).serve_forever()
