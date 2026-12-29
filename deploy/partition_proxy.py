"""Transient CONNECT relay for a dedicated test worker; never terminates TLS."""

import asyncio
import contextlib
import json
import sys


async def run(host, port):
    authority = f"[{host}]:{port}" if ":" in host else f"{host}:{port}"
    blocked = False
    tunnels = set()
    counts = {"to_coordinator": 0, "from_coordinator": 0}

    async def copy(reader, writer, direction):
        while data := await reader.read(65536):
            writer.write(data)
            counts[direction] += len(data)
            await writer.drain()

    async def connect(client, downstream):
        upstream = None
        tunnels.add(downstream)
        try:
            header = await asyncio.wait_for(client.readuntil(b"\r\n\r\n"), 5)
            request = header.split(b"\r\n", 1)[0].split()
            if blocked or len(request) != 3 or request[0] != b"CONNECT" or request[1].lower() != authority.encode("ascii").lower():
                downstream.write(b"HTTP/1.1 503 Service Unavailable\r\nConnection: close\r\n\r\n")
                await downstream.drain()
                return
            remote, upstream = await asyncio.wait_for(asyncio.open_connection(host, port), 5)
            if blocked or downstream.is_closing():
                return
            downstream.write(b"HTTP/1.1 200 Connection Established\r\n\r\n")
            await downstream.drain()
            tasks = [asyncio.create_task(copy(client, upstream, "to_coordinator")),
                     asyncio.create_task(copy(remote, downstream, "from_coordinator"))]
            _, pending = await asyncio.wait(tasks, return_when=asyncio.FIRST_COMPLETED)
            for task in pending:
                task.cancel()
            await asyncio.gather(*tasks, return_exceptions=True)
        except (OSError, TimeoutError, asyncio.IncompleteReadError, asyncio.LimitOverrunError):
            pass
        finally:
            if upstream is not None:
                upstream.close()
            downstream.close()
            tunnels.discard(downstream)

    loop = asyncio.get_running_loop()
    stdin = asyncio.StreamReader()
    pipe, _ = await loop.connect_read_pipe(lambda: asyncio.StreamReaderProtocol(stdin), sys.stdin)
    server = await asyncio.start_server(connect, "127.0.0.1", 0, limit=4096)
    try:
        async with server:
            print(server.sockets[0].getsockname()[1], flush=True)
            while command := await stdin.readline():
                if command == b"block\n":
                    blocked = True
                    for tunnel in tunnels:
                        tunnel.close()
                elif command == b"resume\n":
                    blocked = False
                elif command == b"stats\n":
                    print(json.dumps(counts), flush=True)
                    continue
                else:
                    raise ValueError("unknown partition command")
                print("ok", flush=True)
    finally:
        pipe.close()
        for tunnel in tunnels:
            with contextlib.suppress(OSError):
                tunnel.close()


if __name__ == "__main__":
    asyncio.run(run(sys.argv[1], int(sys.argv[2])))
