#!/bin/sh
# Disposable keys inside a lab container only. Never reuse for production.
set -eu
test -f /.dockerenv
cd /labdata
umask 077
mkdir tls
cd tls
openssl req -new -x509 -nodes -newkey ec -pkeyopt ec_paramgen_curve:prime256v1 -days 1 \
    -subj /CN=lab -keyout ca.key -out etcd-ca.pem
for name in server broker; do
    openssl req -new -nodes -newkey ec -pkeyopt ec_paramgen_curve:prime256v1 \
        -subj /CN=$name -keyout "$name.key" -out "$name.csr"
    if test "$name" = server; then
        printf 'subjectAltName=IP:127.0.0.1\nextendedKeyUsage=serverAuth,clientAuth\n' >ext
    else
        printf 'extendedKeyUsage=clientAuth\n' >ext
    fi
    openssl x509 -req -in "$name.csr" -CA etcd-ca.pem -CAkey ca.key -CAcreateserial \
        -extfile ext -days 1 -out "$name.pem"
done
