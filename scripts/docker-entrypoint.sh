#!/bin/sh
set -eu

# pcscd daemonizes after startup. Keep failure non-fatal so modem-only
# deployments remain usable and the UI can report a reader diagnostic.
if [ "$(id -u)" = "0" ] && command -v pcscd >/dev/null 2>&1; then
  mkdir -p /run/pcscd
  pcscd || echo "warning: pcscd failed to start; USB SIM readers may be unavailable" >&2
fi

IMAGE_BIN="${VOCAT_IMAGE_BIN:-/opt/vocat/bin/vocat}"
DATA_BIN="${VOCAT_DATA_BIN:-/opt/vocat/data/bin/vocat}"
CLI_LINK="${VOCAT_CLI_LINK:-/usr/local/bin/vocat}"

extract_version() {
  "$1" version 2>/dev/null | awk '
    NR == 1 {
      for (i = 1; i <= NF; i++) {
        tok = $i
        sub(/^v/, "", tok)
        if (tok ~ /^[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?(\+[0-9A-Za-z.-]+)?$/) {
          print tok
          exit
        }
      }
    }
  '
}

# Returns 0 iff $2 (latest) is strictly newer than $1 (current) per SemVer 2.0.
is_newer_version() {
  awk -v cur="$1" -v lat="$2" '
    function split_ver(raw, out,    plus, dash, core, n, i, parts) {
      sub(/^v/, "", raw)
      plus = index(raw, "+")
      if (plus > 0) raw = substr(raw, 1, plus - 1)
      dash = index(raw, "-")
      if (dash > 0) {
        out["pre"] = substr(raw, dash + 1)
        core = substr(raw, 1, dash - 1)
        if (out["pre"] == "") return 0
      } else {
        out["pre"] = ""
        core = raw
      }
      n = split(core, parts, ".")
      if (n != 3) return 0
      for (i = 1; i <= 3; i++) {
        if (parts[i] !~ /^(0|[1-9][0-9]*)$/) return 0
        out[i] = parts[i] + 0
      }
      return 1
    }
    function cmp_pre(a, b,    pa, pb, na, nb, len, i, ia, ib) {
      na = split(a, pa, ".")
      nb = split(b, pb, ".")
      len = (na < nb ? na : nb)
      for (i = 1; i <= len; i++) {
        if (pa[i] == pb[i]) continue
        ia = (pa[i] ~ /^[0-9]+$/)
        ib = (pb[i] ~ /^[0-9]+$/)
        if (ia && ib) return ((pa[i] + 0) < (pb[i] + 0) ? -1 : 1)
        if (ia) return -1
        if (ib) return 1
        return (pa[i] < pb[i] ? -1 : 1)
      }
      if (na < nb) return -1
      if (na > nb) return 1
      return 0
    }
    BEGIN {
      if (!split_ver(cur, c) || !split_ver(lat, l)) exit 1
      for (i = 1; i <= 3; i++) {
        if (c[i] != l[i]) exit (l[i] > c[i] ? 0 : 1)
      }
      if (c["pre"] == l["pre"]) exit 1
      if (c["pre"] != "" && l["pre"] == "") exit 0
      if (c["pre"] == "") exit 1
      exit (cmp_pre(c["pre"], l["pre"]) < 0 ? 0 : 1)
    }
  '
}

sync_cli_link() {
  target="$1"
  link_dir="$(dirname "$CLI_LINK")"
  if [ -d "$link_dir" ] && [ -w "$link_dir" ]; then
    ln -sf "$target" "$CLI_LINK" 2>/dev/null || true
  fi
}

if [ -x "$DATA_BIN" ]; then
  DATA_VER="$(extract_version "$DATA_BIN" || true)"
  IMAGE_VER="$(extract_version "$IMAGE_BIN" || true)"
  if [ -n "$DATA_VER" ] && { [ -z "$IMAGE_VER" ] || is_newer_version "$IMAGE_VER" "$DATA_VER"; }; then
    sync_cli_link "$DATA_BIN"
    exec "$DATA_BIN" "$@"
  fi
  echo "removing stale data binary (${DATA_VER:-unreadable}) in favor of image binary (${IMAGE_VER:-unknown})" >&2
  rm -f "$DATA_BIN" "${DATA_BIN}.previous" 2>/dev/null || true
fi

sync_cli_link "$IMAGE_BIN"
exec "$IMAGE_BIN" "$@"
