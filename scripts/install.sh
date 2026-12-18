#!/bin/sh
# Install the latest stable Kamacu release for this user. No service or shell edits.
set -eu

fail() { printf 'Kamacu: %s\n' "$*" >&2; exit 1; }
for tool in curl tar awk mktemp; do
  command -v "$tool" >/dev/null || fail "Install $tool and try again."
done
if command -v sha256sum >/dev/null; then
  digest() { sha256sum < "$1"; }
elif command -v shasum >/dev/null; then
  digest() { shasum -a 256 < "$1"; }
else
  fail "Install sha256sum or shasum to verify the download."
fi
case "$(uname -s)" in
  Linux) os=linux ;;
  Darwin) os=darwin ;;
  *) fail "Prebuilt releases support Linux and macOS." ;;
esac
case "$(uname -m)" in
  arm64|aarch64) arch=arm64 ;;
  x86_64|amd64) arch=amd64 ;;
  *) fail "Prebuilt releases require an x86-64 or ARM64 processor." ;;
esac

dir=${KAMACU_INSTALL_DIR:-"$HOME/.local/bin"}
case "$dir" in /*) ;; *) fail "KAMACU_INSTALL_DIR must be an absolute path." ;; esac
dest=$dir/kamacu
if [ -L "$dest" ] || { [ -e "$dest" ] && [ ! -f "$dest" ]; }; then
  fail "$dest is a link or special file. Choose another KAMACU_INSTALL_DIR."
fi
mkdir -p "$dir"
# Stage on the destination filesystem so updates are a single rename.
tmp=$(mktemp -d "$dir/.kamacu-install.XXXXXXXX")
trap 'rm -rf "$tmp"' EXIT
trap 'exit 1' HUP INT TERM
releases=https://github.com/jordeu/kamacu/releases
download() {
  curl -q --proto '=https' --proto-redir '=https' -fsSL --retry 2 --connect-timeout 15 "$@"
}
printf 'Looking up the latest Kamacu release for %s/%s…\n' "$os" "$arch"
url=$(download -I -o /dev/null -w '%{url_effective}' "$releases/latest") ||
  fail "Could not reach GitHub releases. Check your connection."
tag=${url##*/}
printf '%s\n' "$tag" | grep -Eq '^v[0-9]+\.[0-9]+\.[0-9]+$' ||
  fail "Could not identify a stable release at $releases/latest."
version=${tag#v}
asset=kamacu_${version}_${os}_${arch}.tar.gz
base=$releases/download/$tag
printf 'Downloading %s…\n' "$asset"
download -o "$tmp/archive" "$base/$asset"
download -o "$tmp/checksums" "$base/checksums.txt"
expected=$(awk -v file="$asset" '$2 == file {print $1}' "$tmp/checksums")
result=$(digest "$tmp/archive")
actual=${result%% *}
[ -n "$expected" ] && [ "$actual" = "$expected" ] ||
  fail "SHA-256 verification failed for $asset. Nothing was installed."
tar -xOzf "$tmp/archive" kamacu > "$tmp/kamacu"
chmod 755 "$tmp/kamacu"
installed=$("$tmp/kamacu" --version) || fail "The downloaded binary did not start."
[ "$installed" = "$version" ] || fail "Expected $version, got $installed. Nothing was installed."
mv -f "$tmp/kamacu" "$dest"
printf 'Installed Kamacu %s at %s\n' "$version" "$dest"

command -v git >/dev/null || printf 'Install Git before adding your first project.\n'
command -v tmux >/dev/null || printf 'Install tmux if you want to use the tmux shell option.\n'
if ! command -v claude >/dev/null && ! command -v codex >/dev/null; then
  printf 'For monitoring, use a signed-in Claude Code or Codex CLI, or configure a model endpoint.\n'
fi
if [ "$(command -v kamacu || true)" != "$dest" ]; then
  printf 'Use the full path below. To use the short command, put %s first on PATH.\n' "$dir"
fi
printf 'Start with "%s" serve\nOpen http://127.0.0.1:7333 and configure terminal monitoring in Settings.\n' "$dest"
printf 'If Kamacu is already running, restart it when ready to use the new version.\n'
