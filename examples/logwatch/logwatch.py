"""Logwatch: turn an access log into an incident summary on a Parallax cluster."""
import argparse
import os
import random
import sys
import time
from pathlib import Path

from parallax_runtime import Parallax, ParallaxError


def demo_log(count=8000):
    """A repeatable day of traffic with a checkout outage in the middle."""
    rng = random.Random(7)
    paths = ["/", "/products", "/products/42", "/cart", "/checkout", "/api/search?q=shoes"]
    for i in range(count):
        path = rng.choices(paths, weights=[30, 25, 15, 10, 8, 12])[0]
        outage = path == "/checkout" and count * 0.4 < i < count * 0.6
        status = 503 if outage and rng.random() < 0.7 else rng.choices([200, 304, 404], weights=[90, 7, 3])[0]
        millis = rng.randint(1500, 4000) if outage else int(rng.lognormvariate(3.4, 0.7)) + 1
        second = i * 86400 // count
        clock = f"{second // 3600:02}:{second // 60 % 60:02}:{second % 60:02}"
        yield f'10.0.{rng.randrange(4)}.{rng.randrange(256)} - - [29/Dec/2026:{clock} +0000] "GET {path} HTTP/1.1" {status} 512 {millis}'


def show(report):
    p95 = report["p95_ms"]
    print(f"\n{report['requests']:,} requests, {report['error_rate']:.1%} server errors, p95 "
          + (f"under {p95} ms" if p95 else "over 5 s"))
    if report["malformed"]:
        print(f"{report['malformed']:,} lines were not recognised")
    for title, key in (("Busiest", "busiest"), ("Failing", "failing")):
        print(f"\n{title}")
        for entry in report[key]:
            print(f"  {entry['path']:<16}{entry['hits']:>7,} hits {entry['errors']:>6,} errors")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("log", nargs="?", type=Path, help="access log (default: generated demo traffic)")
    parser.add_argument("--node", help="worker to start on")
    parser.add_argument("--move-to", help="migrate the running job to this worker")
    args = parser.parse_args()
    lines = args.log.read_text(errors="replace").splitlines() if args.log else list(demo_log())

    client = Parallax(os.environ["PARALLAX_URL"], os.environ["PARALLAX_TOKEN"],
                      ca_file=os.environ.get("PARALLAX_CA_FILE") or None)
    module = client.deploy_file("logwatch", Path(__file__).with_name("analyze.py"))
    job = client.submit(module.digest, {"lines": lines}, args.node)
    print(f"Analysing {len(lines):,} lines on {job.owner}")

    if args.move_to:
        while job.status == "running" and job.sequence < 3:
            time.sleep(0.1)
            job = client.job(job.id)
        client.migrate(job.id, args.move_to)
        print(f"Moving to {args.move_to} after checkpoint {job.sequence}")

    job = client.wait(job.id, timeout=300)
    print(f"Finished on {job.owner} after {job.sequence} checkpoints")
    show(job.json())


if __name__ == "__main__":
    try:
        main()
    except KeyError as error:
        sys.exit(f"{error.args[0]} is not set; see examples/README.md")
    except (OSError, ParallaxError) as error:
        sys.exit(f"logwatch: {error}")
