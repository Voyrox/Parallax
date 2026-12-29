import json
from pathlib import Path
import socket
import socketserver
import subprocess
import sys
import threading
import unittest


class Echo(socketserver.BaseRequestHandler):
    def handle(self):
        while data := self.request.recv(4096):
            self.request.sendall(data)


class PartitionRelayTest(unittest.TestCase):
    @unittest.skipUnless(sys.platform.startswith("linux"), "runs the SSH relay as a Linux subprocess")
    def test_disconnect_resume_and_count_bytes(self):
        with socketserver.ThreadingTCPServer(("127.0.0.1", 0), Echo) as upstream:
            server = threading.Thread(target=upstream.serve_forever, daemon=True)
            server.start()
            host, port = upstream.server_address
            relay = Path(__file__).with_name("partition_proxy.py")
            try:
                with subprocess.Popen([sys.executable, "-u", str(relay), host, str(port)],
                                      stdin=subprocess.PIPE, stdout=subprocess.PIPE, text=True) as proc:
                    try:
                        relay_port = int(proc.stdout.readline())

                        def exchange(command):
                            proc.stdin.write(command + "\n")
                            proc.stdin.flush()
                            return proc.stdout.readline().strip()

                        def request(client, target):
                            client.sendall(f"CONNECT {target} HTTP/1.1\r\n\r\n".encode())
                            with client.makefile("rb") as stream:
                                return stream.readline()

                        address = ("127.0.0.1", relay_port)
                        authority = f"{host}:{port}"
                        with socket.create_connection(address, timeout=3) as client:
                            self.assertIn(b"200", request(client, authority))
                            client.sendall(b"ping")
                            self.assertEqual(client.recv(4, socket.MSG_WAITALL), b"ping")
                            self.assertEqual(json.loads(exchange("stats")), {"to_coordinator": 4, "from_coordinator": 4})
                            self.assertEqual(exchange("block"), "ok")
                            self.assertEqual(client.recv(1), b"")
                        with socket.create_connection(address, timeout=3) as client:
                            self.assertIn(b"503", request(client, authority))
                        self.assertEqual(exchange("resume"), "ok")
                        with socket.create_connection(address, timeout=3) as client:
                            self.assertIn(b"503", request(client, "example.invalid:443"))
                        with socket.create_connection(address, timeout=3) as client:
                            self.assertIn(b"200", request(client, authority))
                    finally:
                        proc.stdin.close()
                        try:
                            self.assertEqual(proc.wait(timeout=5), 0)
                        except subprocess.TimeoutExpired:
                            proc.kill()
                            raise
            finally:
                upstream.shutdown()
                server.join(timeout=5)


if __name__ == "__main__":
    unittest.main()
