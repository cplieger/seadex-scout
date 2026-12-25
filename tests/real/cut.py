"""Stands in front of a library server and passes every byte on. Only the
answer to "fetch this release" never comes back: the line is cut after the
server has done it."""

import contextlib
import socket
import socketserver
import sys
import threading

SERVER = (sys.argv[1], int(sys.argv[2]))


class Line(socketserver.BaseRequestHandler):
    def handle(self):
        self.cut = False
        with (
            contextlib.suppress(OSError),
            socket.create_connection(SERVER, timeout=300) as server,
        ):
            threading.Thread(target=self.answers, args=(server,), daemon=True).start()
            while said := self.request.recv(65536):
                first = said.split(b"\r\n", 1)[0].split(b" ")
                if first[0] == b"POST" and first[1].endswith(b"/release"):
                    self.cut = True
                server.sendall(said)

    def answers(self, server):
        with contextlib.suppress(OSError):
            while said := server.recv(65536):
                if self.cut:
                    print("cut", said.split(b"\r\n", 1)[0].decode(), flush=True)
                    break
                self.request.sendall(said)
        with contextlib.suppress(OSError):
            self.request.shutdown(socket.SHUT_RDWR)


class Lines(socketserver.ThreadingTCPServer):
    allow_reuse_address = True
    daemon_threads = True


Lines(("", SERVER[1]), Line).serve_forever()
