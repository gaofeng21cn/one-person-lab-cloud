#!/bin/sh
set -eu

IMAGE_BIN=/usr/local/bin/opl-cloud
BIN_DIR=${OPL_SYSTEM_BIN_DIR:-/var/lib/opl/bin}
ACTIVE_BIN="$BIN_DIR/opl-cloud"
SEED_MARKER="$BIN_DIR/.image-seed-version"

case "${1:-}" in
  /usr/local/bin/opl-cloud|/usr/local/bin/opl-cloud-composition)
    if [ "${OPL_SYSTEM_UPDATE_MODE:-readonly}" != in_place ]; then exec "$@"; fi
    shift
    ;;
  /*) exec "$@" ;;
esac

if [ "${OPL_SYSTEM_UPDATE_MODE:-readonly}" != in_place ] || ! mkdir -p "$BIN_DIR" || [ ! -w "$BIN_DIR" ]; then
  exec "$IMAGE_BIN" "$@"
fi

identity_field() {
  printf '%s' "$1" | sed -n 's/.*"'"$2"'":"\([^"]*\)".*/\1/p'
}
image_identity="$("$IMAGE_BIN" version --json)"
image_version="$(identity_field "$image_identity" version)"
image_sha="$(identity_field "$image_identity" sha)"
image_seed="$image_version $image_sha"
active_identity="$("$ACTIVE_BIN" version --json 2>/dev/null || true)"
active_version="$(identity_field "$active_identity" version)"
seeded_image="$(cat "$SEED_MARKER" 2>/dev/null || true)"

# A restarted container preserves the staged version, including a rollback.
# A changed image can seed the volume, while a strictly newer active release
# survives an upgrade to an intermediate image.
if [ -z "$active_version" ] || [ "$image_seed" != "$seeded_image" ]; then
  newest="$(printf '%s\n' "$active_version" "$image_version" | sort -V | tail -n 1)"
  if [ -z "$active_version" ] || [ "$newest" = "$image_version" ] || [ "$active_version" = dev ]; then
    tmp="$(mktemp "$BIN_DIR/.image-seed.XXXXXX")"
    trap 'rm -f "$tmp"' EXIT HUP INT TERM
    install -m 0755 "$IMAGE_BIN" "$tmp"
    mv -f "$tmp" "$ACTIVE_BIN"
    trap - EXIT HUP INT TERM
    active_identity="$image_identity"
  fi
  printf '%s\n' "$image_seed" > "$SEED_MARKER"
fi

active_sha="$(identity_field "$active_identity" sha)"
if printf '%s' "$active_sha" | grep -Eq '^[0-9a-fA-F]{40}$'; then
  export OPL_RELEASE_SHA="$active_sha"
fi
exec "$ACTIVE_BIN" "$@"
