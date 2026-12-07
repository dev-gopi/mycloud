#!/usr/bin/env bash
set -euo pipefail

OUT_DIR="${1:-./secrets}"
CA_DIR="$OUT_DIR/ca"
HOST_DIR="$OUT_DIR/host"
WORKER_DIR="$OUT_DIR/worker"
mkdir -p "$CA_DIR" "$HOST_DIR" "$WORKER_DIR"
chmod 700 "$OUT_DIR" "$CA_DIR" "$HOST_DIR" "$WORKER_DIR"
for file in "$CA_DIR/ca.key" "$CA_DIR/ca.crt" "$HOST_DIR/server.key" "$HOST_DIR/server.crt" "$WORKER_DIR/client.key" "$WORKER_DIR/client.crt"; do
  if [[ -e "$file" ]]; then
    echo "Refusing to overwrite existing PKI file: $file" >&2
    exit 1
  fi
done

work_dir="$(mktemp -d)"
trap 'rm -rf "$work_dir"' EXIT

openssl req -x509 -newkey rsa:4096 -nodes \
  -keyout "$CA_DIR/ca.key" -out "$CA_DIR/ca.crt" -days 3650 \
  -subj "/CN=MyCloud Development Host Agent CA" \
  -addext "basicConstraints=critical,CA:TRUE" \
  -addext "keyUsage=critical,keyCertSign,cRLSign"

openssl req -new -newkey rsa:3072 -nodes \
  -keyout "$HOST_DIR/server.key" -out "$work_dir/server.csr" \
  -subj "/CN=localhost"
cat > "$work_dir/server.ext" <<'EXT'
basicConstraints=critical,CA:FALSE
keyUsage=critical,digitalSignature,keyEncipherment
extendedKeyUsage=serverAuth
subjectAltName=DNS:localhost,IP:127.0.0.1
EXT
openssl x509 -req -in "$work_dir/server.csr" -CA "$CA_DIR/ca.crt" -CAkey "$CA_DIR/ca.key" \
  -CAcreateserial -out "$HOST_DIR/server.crt" -days 825 -sha256 -extfile "$work_dir/server.ext"

openssl req -new -newkey rsa:3072 -nodes \
  -keyout "$WORKER_DIR/client.key" -out "$work_dir/client.csr" \
  -subj "/CN=mycloud-provisioner"
cat > "$work_dir/client.ext" <<'EXT'
basicConstraints=critical,CA:FALSE
keyUsage=critical,digitalSignature,keyEncipherment
extendedKeyUsage=clientAuth
subjectAltName=DNS:mycloud-provisioner.local
EXT
openssl x509 -req -in "$work_dir/client.csr" -CA "$CA_DIR/ca.crt" -CAkey "$CA_DIR/ca.key" \
  -CAcreateserial -out "$WORKER_DIR/client.crt" -days 825 -sha256 -extfile "$work_dir/client.ext"

cp "$CA_DIR/ca.crt" "$HOST_DIR/ca.crt"
cp "$CA_DIR/ca.crt" "$WORKER_DIR/ca.crt"
chmod 600 "$CA_DIR/ca.key" "$HOST_DIR/server.key" "$WORKER_DIR/client.key"
chmod 644 "$CA_DIR/ca.crt" "$HOST_DIR/server.crt" "$HOST_DIR/ca.crt" "$WORKER_DIR/client.crt" "$WORKER_DIR/ca.crt"
echo "Development-only host-agent PKI written under $OUT_DIR/{ca,host,worker}"
echo "Mount only $WORKER_DIR into the provisioning worker. Never copy ca.key to worker nodes."
