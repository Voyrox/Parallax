#!/bin/sh
set -eu

root=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
namespace=${PARALLAX_NAMESPACE:-parallax}
image=${PARALLAX_IMAGE:-parallax:local}
case "$image" in
    *[!a-zA-Z0-9._:/@-]*|'') echo "Invalid image reference" >&2; exit 1 ;;
esac
kubectl create namespace "$namespace" --dry-run=client -o yaml | kubectl apply -f -
k() { kubectl -n "$namespace" "$@"; }
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT HUP INT TERM
umask 077

if ! k get secret parallax-tls >/dev/null 2>&1; then
    if [ -n "${PARALLAX_CA_FILE:-}" ]; then echo "Create the parallax-tls Secret before supplying an external CA" >&2; exit 1; fi
    openssl req -x509 -newkey rsa:3072 -sha256 -nodes -days 365 \
        -subj '/CN=parallax-coordinator' \
        -addext 'subjectAltName=DNS:parallax-coordinator,DNS:localhost,IP:127.0.0.1' \
        -addext 'basicConstraints=critical,CA:TRUE' \
        -keyout "$tmp/tls.key" -out "$tmp/tls.crt"
    k create secret tls parallax-tls --cert="$tmp/tls.crt" --key="$tmp/tls.key"
fi
if [ -n "${PARALLAX_CA_FILE:-}" ]; then
    cp "$PARALLAX_CA_FILE" "$tmp/ca.crt"
else
    k get secret parallax-tls -o jsonpath='{.data.tls\.crt}' | base64 -d > "$tmp/ca.crt"
fi
test -s "$tmp/ca.crt"
k create configmap parallax-trust --from-file=ca.crt="$tmp/ca.crt" --dry-run=client -o yaml | k apply -f -
sed "s|image: parallax:local|image: $image|" "$root/coordinator.yaml" | k apply -f -
k rollout status deployment/parallax-coordinator --timeout=180s

for node in node-a node-b; do
    if ! k get secret "parallax-token-$node" >/dev/null 2>&1; then
        k exec deployment/parallax-coordinator -- parallax-runtime token --data /data --role worker --subject "$node" --ttl 720h > "$tmp/token"
        k create secret generic "parallax-token-$node" --from-file=token="$tmp/token"
        rm -f "$tmp/token"
    fi
    if [ "${PARALLAX_NATIVE_GUESTS:-0}" = 1 ]; then
        sed -e "s|image: parallax:local|image: $image|" -e "s/NODE_ID/$node/g" -e 's|"https://parallax-coordinator:8443"]|"https://parallax-coordinator:8443", "--allow-native-guest"]|' "$root/worker.yaml" | k apply -f -
    else
        sed -e "s|image: parallax:local|image: $image|" -e "s/NODE_ID/$node/g" "$root/worker.yaml" | k apply -f -
    fi
    k rollout status "deployment/parallax-worker-$node" --timeout=180s
done

echo "Parallax is deployed in namespace $namespace."
echo "Port-forward: kubectl -n $namespace port-forward svc/parallax-coordinator 8443:8443"
