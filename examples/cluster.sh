#!/bin/sh
# Start a throwaway local cluster for the example projects: one TLS coordinator
# and two workers. Press Ctrl+C to stop it and delete its data.
set -eu
umask 077

root=$(CDPATH= cd -- "$(dirname "$0")/.." && pwd)
runtime=$(command -v parallax-runtime || echo "$root/parallax-runtime")
port=${PARALLAX_PORT:-8443}
if [ ! -x "$runtime" ]; then
    echo "parallax-runtime not found; run 'make install' or 'make runtime' first" >&2
    exit 1
fi

data=$(mktemp -d)
pids=
cleanup() {
    trap - EXIT HUP INT TERM
    for pid in $pids; do kill "$pid" 2>/dev/null || :; done
    wait
    rm -rf "$data" "$root/examples/.env"
}
trap cleanup EXIT
trap 'exit 1' HUP INT TERM

url=https://localhost:$port
ca=$data/managed-tls/ca.crt
"$runtime" cert init --data "$data" --hosts localhost >/dev/null
"$runtime" coordinator --data "$data" --listen "127.0.0.1:$port" --managed-tls 2>"$data/coordinator.log" &
coordinator=$!
pids=$coordinator

tries=0
until PARALLAX_URL=$url PARALLAX_CA_FILE=$ca PARALLAX_TOKEN=$("$runtime" token --data "$data" --subject probe --ttl 1m) "$runtime" nodes >/dev/null 2>&1; do
    tries=$((tries + 1))
    if ! kill -0 "$coordinator" 2>/dev/null || [ "$tries" -ge 50 ]; then
        cat "$data/coordinator.log" >&2
        exit 1
    fi
    sleep 0.2
done

for node in node-a node-b; do
    PARALLAX_CA_FILE=$ca PARALLAX_TOKEN=$("$runtime" token --data "$data" --role worker --subject "$node") \
        "$runtime" worker --id "$node" --url "$url" --allow-native-guest --drain-timeout 0s 2>"$data/$node.log" &
    pids="$pids $!"
done

cat >"$root/examples/.env" <<EOF
PARALLAX_URL=$url
PARALLAX_TOKEN=$("$runtime" token --data "$data" --role operator --subject examples)
PARALLAX_CA_FILE=$ca
NODE_EXTRA_CA_CERTS=$ca
EOF

echo "Cluster ready at $url with workers node-a and node-b."
echo "In another terminal, from the repository root, run:"
echo "  set -a; . examples/.env; set +a"
echo "Press Ctrl+C here to stop."
wait "$coordinator"
