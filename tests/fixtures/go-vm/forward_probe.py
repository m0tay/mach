"""Serve and probe the two native vmnet forwarding rules used by the smoke suite."""

import argparse
import socket
import socketserver
import threading
import time


class TCPProbe(socketserver.StreamRequestHandler):
    def handle(self):
        self.request.settimeout(2)
        token = self.server.token
        if self.rfile.read(len(token)) == token:
            self.wfile.write(token)


class UDPProbe(socketserver.BaseRequestHandler):
    def handle(self):
        data, transport = self.request
        if data == self.server.token:
            transport.sendto(data, self.client_address)


def serve(host, tcp_port, udp_port, token):
    with socketserver.TCPServer((host, tcp_port), TCPProbe) as tcp:
        with socketserver.UDPServer((host, udp_port), UDPProbe) as udp:
            tcp.token = udp.token = token
            thread = threading.Thread(target=tcp.serve_forever, daemon=True)
            thread.start()
            udp.serve_forever()


def probe(host, port, kind, token):
    deadline = time.monotonic() + 15
    while True:
        try:
            with socket.socket(socket.AF_INET, kind) as conn:
                conn.settimeout(1)
                conn.connect((host, port))
                conn.sendall(token)
                if kind == socket.SOCK_STREAM:
                    with conn.makefile("rb") as stream:
                        reply = stream.read(len(token))
                else:
                    reply = conn.recv(256)
            if reply == token:
                return
            raise RuntimeError("unexpected reply")
        except (OSError, RuntimeError) as error:
            if time.monotonic() >= deadline:
                raise RuntimeError(f"{host}:{port} ({kind.name}) did not echo the fixture token") from error
            time.sleep(0.2)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("mode", choices=("serve", "probe"))
    parser.add_argument("host")
    parser.add_argument("tcp_port", type=int)
    parser.add_argument("udp_port", type=int)
    parser.add_argument("token")
    args = parser.parse_args()
    token = args.token.encode("ascii")
    if not 1 <= len(token) <= 256:
        parser.error("expected a fixture token of 1 to 256 bytes")
    if args.mode == "serve":
        serve(args.host, args.tcp_port, args.udp_port, token)
    else:
        probe(args.host, args.tcp_port, socket.SOCK_STREAM, token)
        probe(args.host, args.udp_port, socket.SOCK_DGRAM, token)


if __name__ == "__main__":
    main()
