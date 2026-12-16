#!/bin/sh
# Offline installer checks using real tar archives, isolated HOME and a fake release server.
set -eu
installer=$(cd "$(dirname "$0")" && pwd)/install.sh
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
cd "$tmp"
export HOME="$tmp/home with spaces"
unset KAMACU_INSTALL_DIR
mkdir bin
export PATH="$tmp/bin:$PATH"
cat > bin/uname <<'SCRIPT'
#!/bin/sh
case "$1" in -s) echo "$SYSTEM" ;; -m) echo "$CPU" ;; esac
SCRIPT
cat > bin/curl <<'SCRIPT'
#!/bin/sh
set -eu
while [ "$#" -gt 1 ]; do
  if [ "$1" = -o ]; then shift; out=$1; fi
  shift
done
case "$1" in
  */latest) echo "https://github.com/jordeu/kamacu/releases/tag/${TAG:-v1.2.3}" ;;
  */v1.2.3/"$ASSET") cp "$ASSET" "$out" ;;
  */v1.2.3/checksums.txt) cp checksums.txt "$out" ;;
  *) exit 22 ;;
esac
SCRIPT
chmod +x bin/uname bin/curl
dest="$HOME/.local/bin/kamacu"
archive() {
  printf '#!/bin/sh\necho "%s"\n' "$1" > kamacu
  tar czf "$ASSET" kamacu
  if command -v sha256sum >/dev/null; then sha256sum "$ASSET"; else shasum -a 256 "$ASSET"; fi > checksums.txt
}
reject() {
  if sh "$installer" >log 2>&1; then echo "Unexpected success for $1"; exit 1; fi
  grep -q "$1" log || { cat log; exit 1; }
  [ "$(cat "$dest")" = original ]
}
export SYSTEM CPU ASSET
for platform in "Linux x86_64 linux_amd64" "Linux aarch64 linux_arm64" "Darwin arm64 darwin_arm64" "Darwin x86_64 darwin_amd64"; do
  set -- $platform
  SYSTEM=$1 CPU=$2 ASSET=kamacu_1.2.3_$3.tar.gz
  archive 1.2.3
  sh "$installer" >log
  [ "$("$dest" --version)" = 1.2.3 ]
done
custom="$HOME/Other tools"
KAMACU_INSTALL_DIR="$custom" sh "$installer" >log
[ "$("$custom/kamacu" --version)" = 1.2.3 ]
# Exercise the macOS SHA-256 fallback even on machines that have sha256sum.
if command -v shasum >/dev/null; then
  mkdir mac
  for tool in sh curl uname mkdir mktemp awk grep shasum tar gzip chmod cp rm mv; do
    ln -s "$(command -v "$tool")" "mac/$tool"
  done
  PATH="$tmp/mac" KAMACU_INSTALL_DIR="$HOME/mac" sh "$installer" >log
  [ "$("$HOME/mac/kamacu" --version)" = 1.2.3 ]
fi
echo original > "$dest"
KAMACU_INSTALL_DIR=relative reject 'absolute path'
cp checksums.txt duplicate
cat duplicate >> checksums.txt
reject SHA-256
archive 1.2.3
echo 'bad archive' >> "$ASSET"
reject SHA-256
: > checksums.txt
reject SHA-256
archive 9.9.9
reject 'Expected 1.2.3'
TAG=vbad reject 'stable release'
CPU=unsupported reject 'processor'
mv "$dest" original
ln -s "$tmp/original" "$dest"
reject 'link or special file'
[ -L "$dest" ]
[ -z "$(find "$HOME" -name '.kamacu-install.*' -print)" ]
echo "Installer checks passed."
