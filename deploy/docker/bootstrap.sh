#!/bin/sh
set -eu
umask 077

if [ ! -s /tls/tls.crt ] && [ ! -s /tls/tls.key ]; then
    openssl req -x509 -newkey rsa:3072 -sha256 -nodes -days 365 \
        -subj '/CN=coordinator' \
        -addext 'subjectAltName=DNS:coordinator,DNS:localhost,IP:127.0.0.1' \
        -addext 'basicConstraints=critical,CA:TRUE' \
        -keyout /tls/tls.key -out /tls/tls.crt
fi
test -s /tls/tls.crt
test -s /tls/tls.key
cp /tls/tls.crt /trust/ca.crt
chmod 644 /trust/ca.crt

parallax-runtime token --data /data --role worker --subject node-a --ttl 720h > /tokens/a/.token
mv /tokens/a/.token /tokens/a/token
parallax-runtime token --data /data --role worker --subject node-b --ttl 720h > /tokens/b/.token
mv /tokens/b/.token /tokens/b/token
