#!/usr/bin/env bash
# Linux host. Needs Go, gcc and LVGL 9.6 sources. Pass --online to exercise
# desktop forwarding, signature verification and catalog retry against edge.
set -euo pipefail
cd "$(dirname "$0")/../.."
root=$PWD
ports=${PEACOCK_PORTS_DIR:-$root/../peacock-ports}
src=$ports/base/peacock-oobe
lv=${LVGL_DIR:-$root/../PRP/out/xiaomi-daisy/tools/gui-src/lvgl-9.6.0}
test -f "$lv/include/lvgl/lvgl.h" || { echo "Set LVGL_DIR to LVGL 9.6.0"; exit 1; }
tmp=$(mktemp -d)
cleanup() {
    if [[ -n ${pid:-} ]]; then kill "$pid" 2>/dev/null || true; fi
    rm -r -- "$tmp"
}
trap cleanup EXIT
go test -c -o "$tmp/client" ./internal/oobe
go build -ldflags '-X main.listenAddress=127.0.0.1:4242' -o "$tmp/oobed" "$src/oobed.go"
cd "$tmp"
if [[ ${1:-} == --online ]]; then
    cp "$root/../PRP/initramfs/rootfs/etc/feather/genmirror.pub" .
    export OOBE_SIM_ONLINE=1
else
    export SIM_BLUEPRINT="$ports/blueprints/alpine"
fi
# Isolate runtime paths, force no Wi-Fi and shorten the retry budget.
sed -e 's|/proc/net/route|/dev/null|g;s|/tmp/oobe-|./oobe-|g' \
    -e 's|/sbin/peacock-oobe|./no-installer|g;s/OOBE_FETCH_MAX_TRIES 4/OOBE_FETCH_MAX_TRIES 1/' \
    "$src/oobe_wizard.c" >oobe_wizard.c
flags=(-O1 -Wno-deprecated-declarations -ffunction-sections -fdata-sections -std=c11 -D_GNU_SOURCE
       -DLV_CONF_INCLUDE_SIMPLE=1 -I. -I"$src" -I"$lv/include" -I"$lv/src")
if [[ -n ${LVGL_LIB:-} ]]; then
    objects=("$LVGL_LIB")
else
    mapfile -t objects < <(find "$lv/src" -name '*.c')
fi
gcc "${flags[@]}" '-DOOBED_PATH="./oobed"' -Wl,--gc-sections "$root/tools/oobe-sim/main.c" \
    "$src"/{prp_net_ui,pk_*,blueprint,toml,bp_verify,tweetnacl}.c "${objects[@]}" -lm -lpthread -o wizard
./wizard >code &
pid=$!
for _ in {1..60}; do [[ -s code ]] && break; sleep 0.1; done
test -s code || { echo "Simulator failed to listen on loopback port 4242"; exit 1; }
OOBE_SIM_CODE=$(cat code) ./client -test.v -test.run TestSimulator
wait "$pid"
