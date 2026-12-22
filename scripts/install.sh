#!/bin/sh
set -eu

REPO="Axpace/Axpace"
BINARY="axpace"

say() {
  printf '%s\n' "$*"
}

err() {
  printf 'error: %s\n' "$*" >&2
  exit 1
}

need_cmd() {
  command -v "$1" >/dev/null 2>&1 || err "required command not found: $1"
}

detect_os() {
  os=$(uname -s | tr '[:upper:]' '[:lower:]')
  case "$os" in
    darwin) printf 'darwin' ;;
    linux) printf 'linux' ;;
    *) err "unsupported operating system: $os (download binaries from https://github.com/$REPO/releases)" ;;
  esac
}

detect_arch() {
  arch=$(uname -m)
  case "$arch" in
    x86_64 | amd64) printf 'amd64' ;;
    arm64 | aarch64) printf 'arm64' ;;
    *) err "unsupported architecture: $arch (download binaries from https://github.com/$REPO/releases)" ;;
  esac
}

resolve_version() {
  if [ -n "${AXPACE_VERSION:-}" ]; then
    printf '%s' "${AXPACE_VERSION#v}"
    return
  fi
  tag=$(curl -fsSL "https://api.github.com/repos/$REPO/releases/latest" \
    | sed -n 's/.*"tag_name":[[:space:]]*"\([^"]*\)".*/\1/p' \
    | head -n 1)
  [ -n "$tag" ] || err "failed to determine latest release tag from GitHub"
  printf '%s' "${tag#v}"
}

verify_checksum() {
  archive_path="$1"
  checksums_path="$2"
  archive_name="$3"

  expected=$(awk -v f="$archive_name" '$2 == f || $2 == ("*" f) { print $1; exit }' "$checksums_path")
  [ -n "$expected" ] || err "checksum entry not found for $archive_name"

  if command -v sha256sum >/dev/null 2>&1; then
    actual=$(sha256sum "$archive_path" | awk '{ print $1 }')
  elif command -v shasum >/dev/null 2>&1; then
    actual=$(shasum -a 256 "$archive_path" | awk '{ print $1 }')
  else
    err "sha256sum or shasum is required to verify download integrity"
  fi

  if [ "$expected" != "$actual" ]; then
    err "checksum mismatch for $archive_name (expected $expected, got $actual)"
  fi
}

main() {
  need_cmd curl
  need_cmd tar
  need_cmd awk
  need_cmd sed

  os=$(detect_os)
  arch=$(detect_arch)
  ver=$(resolve_version)

  if [ -n "${AXPACE_INSTALL_DIR:-}" ]; then
    install_dir="$AXPACE_INSTALL_DIR"
  elif [ -d "/usr/local/bin" ] && [ -w "/usr/local/bin" ]; then
    install_dir="/usr/local/bin"
  else
    install_dir="$HOME/.local/bin"
  fi

  archive="${BINARY}_${ver}_${os}_${arch}.tar.gz"
  base_url="https://github.com/$REPO/releases/download/v${ver}"

  tmpdir=$(mktemp -d)
  trap 'rm -rf "$tmpdir"' EXIT INT TERM

  say "Downloading $BINARY v$ver ($os/$arch)..."
  curl -fsSL "$base_url/$archive" -o "$tmpdir/$archive"
  curl -fsSL "$base_url/checksums.txt" -o "$tmpdir/checksums.txt"

  verify_checksum "$tmpdir/$archive" "$tmpdir/checksums.txt" "$archive"
  tar -xzf "$tmpdir/$archive" -C "$tmpdir"

  [ -f "$tmpdir/$BINARY" ] || err "extracted archive missing $BINARY binary"

  mkdir -p "$install_dir"
  install -m 0755 "$tmpdir/$BINARY" "$install_dir/$BINARY"

  say "Installed $BINARY to $install_dir/$BINARY"
  case ":$PATH:" in
    *":$install_dir:"*) ;;
    *)
      say "Note: $install_dir is not in your PATH. Add it with:"
      say "  export PATH=\"$install_dir:\$PATH\""
      ;;
  esac

  "$install_dir/$BINARY" --version
}

main "$@"
