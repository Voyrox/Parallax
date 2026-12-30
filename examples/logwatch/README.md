# Logwatch

**Find out what broke from your access logs.**

Logwatch reads a web server log and reports the error rate, p95 latency, busiest pages, and failing pages. The analysis runs on a Parallax cluster and saves its progress every 250 lines, so losing a machine doesn't mean starting again.

```text
Analysing 8,000 lines on node-a
Moving to node-b after checkpoint 3
Finished on node-b after 32 checkpoints

8,000 requests, 1.2% server errors, p95 under 250 ms

Busiest
  /                 2,407 hits      0 errors
  /products         2,032 hits      0 errors
  /products/42      1,171 hits      0 errors
  /api/search         964 hits      0 errors
  /cart               797 hits      0 errors

Failing
  /checkout           629 hits     96 errors
```

## Run it

[Start the example cluster](../README.md#start-a-local-cluster), then from the repository root:

```sh
cd examples/logwatch
python3 -m venv .venv && . .venv/bin/activate
pip install -r requirements.txt
python logwatch.py
```

With no file, it analyses generated traffic that includes a checkout outage. To use your own log, or to move the job while it runs:

```sh
python logwatch.py access.log
python logwatch.py --node node-a --move-to node-b
```

Lines use the common log format with the response time in milliseconds at the end:

```text
10.0.0.1 - - [29/Dec/2026:10:15:00 +0000] "GET /cart HTTP/1.1" 200 512 34
```

## How it works

- [`logwatch.py`](logwatch.py) deploys the guest, submits the log lines, and prints the report using the [Python SDK](../../sdk/python/).
- [`analyze.py`](analyze.py) runs on the worker. Its checkpoint holds only the running counts and the current line number.

A job's input is limited to 1 MiB, about 10,000 lines. For bigger logs, submit one job per chunk and add up the reports. p95 is the upper edge of a latency bucket, not an exact value.

Run the tests with `python -m unittest`.
