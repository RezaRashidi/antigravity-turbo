#!/usr/bin/env bash
# Fast cached installer for Gio Linux build headers/libs on GitHub Actions runners.
# Uses cached .deb archives in /tmp/gio-apt-debs (~2s offline dpkg install on cache hit)
# and falls back to timeout-bounded apt-get on cache miss or base-image version drift.
set -euo pipefail

CACHE_DIR="${GIO_APT_CACHE_DIR:-/tmp/gio-apt-debs}"
PKGS=(
  pkg-config
  libwayland-dev
  libx11-dev
  libx11-xcb-dev
  libxkbcommon-x11-dev
  libxcursor-dev
  libxfixes-dev
  libegl1-mesa-dev
  libgles2-mesa-dev
  libvulkan-dev
)

check_headers_ready() {
  command -v pkg-config >/dev/null 2>&1 &&
    pkg-config --exists wayland-client x11 x11-xcb xkbcommon-x11 xcursor xfixes egl glesv2 vulkan 2>/dev/null
}

if check_headers_ready; then
  echo "[gio-deps] already installed"
  exit 0
fi

shopt -s nullglob
cached_debs=("$CACHE_DIR"/*.deb)
shopt -u nullglob

if [ "${#cached_debs[@]}" -gt 0 ]; then
  echo "[gio-deps] installing ${#cached_debs[@]} cached .deb packages from ${CACHE_DIR}..."
  if sudo DEBIAN_FRONTEND=noninteractive dpkg -i --force-confold "${cached_debs[@]}" >/dev/null 2>&1 && check_headers_ready; then
    echo "[gio-deps] installed from cache"
    exit 0
  fi
  echo "[gio-deps] cached .deb install incomplete; falling back to apt-get..."
fi

sudo mkdir -p "$CACHE_DIR/partial"
APT_OPTS=(
  -o Acquire::Retries=3
  -o Acquire::http::Timeout=15
  -o Acquire::https::Timeout=15
  -o "Dir::Cache::archives=${CACHE_DIR}"
)

sudo DEBIAN_FRONTEND=noninteractive apt-get "${APT_OPTS[@]}" update -qq
sudo DEBIAN_FRONTEND=noninteractive apt-get "${APT_OPTS[@]}" install -f -qq -y --no-install-recommends "${PKGS[@]}"
sudo rm -rf "$CACHE_DIR/partial" "$CACHE_DIR/lock"
sudo chmod -R a+rX "$CACHE_DIR"
echo "[gio-deps] installed via apt-get and cached in ${CACHE_DIR}"
