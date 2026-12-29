#!/bin/sh
set -eu
umask 077

if [ ! -s /data/managed-tls/server.pem ]; then
    parallax-runtime cert init --data /data --hosts coordinator,localhost,127.0.0.1
fi
parallax-runtime cert status --data /data
cp /data/managed-tls/ca.crt /trust/ca.crt
chmod 644 /trust/ca.crt

parallax-runtime token --data /data --role worker --subject node-a --ttl 720h > /tokens/a/.token
mv /tokens/a/.token /tokens/a/token
parallax-runtime token --data /data --role worker --subject node-b --ttl 720h > /tokens/b/.token
mv /tokens/b/.token /tokens/b/token
