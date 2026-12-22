#!/bin/sh
# Authenticode-signs a Windows program with osslsigncode, with an RFC 3161 timestamp, when a certificate is supplied
# through the environment (names in .env.example). Without one it leaves the file unsigned and says so.
# Usage: tools/sign-windows.sh <file.exe>
set -eu
file="${1:?usage: sign-windows.sh <file.exe>}"
if [ -z "${V2V_SIGN_CERT_FILE:-}" ]; then
  echo "NOTICE: $file is NOT SIGNED: V2V_SIGN_CERT_FILE is not set. Windows Defender can still quarantine an unsigned agent (issue #865)." >&2
  exit 0
fi
[ -f "$V2V_SIGN_CERT_FILE" ] || { echo "sign-windows: the certificate file $V2V_SIGN_CERT_FILE does not exist" >&2; exit 1; }
command -v osslsigncode >/dev/null 2>&1 || { echo "sign-windows: V2V_SIGN_CERT_FILE is set but osslsigncode is not installed; install it, or unset the variable to build unsigned" >&2; exit 1; }
ts="${V2V_SIGN_TIMESTAMP_URL:-http://timestamp.digicert.com}"
tmp="$file.signing"
trap 'rm -f "$tmp"' EXIT
if [ -n "${V2V_SIGN_CERT_PASSWORD_FILE:-}" ]; then
  [ -f "$V2V_SIGN_CERT_PASSWORD_FILE" ] || { echo "sign-windows: the password file $V2V_SIGN_CERT_PASSWORD_FILE does not exist" >&2; exit 1; }
  osslsigncode sign -h sha256 -pkcs12 "$V2V_SIGN_CERT_FILE" -readpass "$V2V_SIGN_CERT_PASSWORD_FILE" -ts "$ts" -in "$file" -out "$tmp" >/dev/null
else
  osslsigncode sign -h sha256 -pkcs12 "$V2V_SIGN_CERT_FILE" -ts "$ts" -in "$file" -out "$tmp" >/dev/null
fi
mv "$tmp" "$file"
echo "signed $file with a timestamp from $ts"
