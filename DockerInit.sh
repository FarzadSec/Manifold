#!/bin/sh
set -e
# $1 is Docker's TARGETARCH and $2 its TARGETVARIANT (v6/v7 on arm). The
# platform names match the release archives and the mtg-multi packages.
case $1 in
    amd64 | "")
        PLATFORM="amd64"
        ;;
    arm64 | armv8 | aarch64)
        PLATFORM="arm64"
        ;;
    arm | arm32 | armv7)
        PLATFORM="armv7"
        if [ "$2" = "v6" ]; then
            PLATFORM="armv6"
        fi
        ;;
    armv6)
        PLATFORM="armv6"
        ;;
    386 | i386)
        PLATFORM="386"
        ;;
    *)
        echo "DockerInit: unsupported architecture '$1'" >&2
        exit 1
        ;;
esac
# Every program is pinned by version and SHA-256: TLS vouches for the server, not for what it serves.
# Xray's sums are its release's .dgst SHA2-256, mtg-multi's its published checksums file, both checked
# against the archives themselves.
XRAY_VER="v26.11.9"
MTG_MULTI_VER="v1.17.0"
case $PLATFORM in
    amd64)
        XRAY_ZIP="64"
        XRAY_SHA256="b651f7e1d9966ee2c1b1ee1bf8b52c72771824d3065dce96bbc8bcc19ed95f82"
        MTG_SHA256="583eeb93790e60c6b8472aabce7256a2f24d944e7a774bb023eab123bb4b8c1d"
        ;;
    arm64)
        XRAY_ZIP="arm64-v8a"
        XRAY_SHA256="64ed6858982a7f5eb85d88b811089063bd4f17561f4c8f44e0f1dc8e6f6430be"
        MTG_SHA256="1f5d62e78a421dd38339e985667500144b056dd938c3101409d05db5ab4f42e3"
        ;;
    armv7)
        XRAY_ZIP="arm32-v7a"
        XRAY_SHA256="19c51e08a6562705fb1cb032a84fd87df21d7e27b194f035be7e754dbe3a97b3"
        MTG_SHA256="aeb60b834f86aacc22cd1cdd9b17727eb56ef18c29060557118c3a9fafe9d562"
        ;;
    armv6)
        XRAY_ZIP="arm32-v6"
        XRAY_SHA256="955be2b84854ba566b2afc6c20186967e5a0ce7b2078e0f4e9a99e3aac662f38"
        MTG_SHA256="b4b5d5df219d8c64f4afebcf01cfb10f03b932abd23263e68f38312ad1e2359d"
        ;;
    386)
        XRAY_ZIP="32"
        XRAY_SHA256="225343a01db48e23c1d3091e7fa45971b0d12c20943927846a4a87da374e384d"
        MTG_SHA256="f66204a2cdc6cbe33b134efe64af018586f43053b6d440187ef99c5a86ca60b9"
        ;;
esac
# check_sha256 FILE SUM: stops the build unless FILE has that SHA-256.
check_sha256() {
    if [ "$(sha256sum "$1" | cut -d' ' -f1)" != "$2" ]; then
        echo "DockerInit: $1 does not match the SHA-256 it must have ($2)" >&2
        exit 1
    fi
}
# The panel looks binaries up by GOARCH; on arm Xray's is "arm32"
# (internal/xray/process.go) and mtg's plain "arm", as install.sh renames them.
case $PLATFORM in
    armv7 | armv6)
        XRAY_BIN="xray-linux-arm32"
        MTG_BIN="mtg-linux-arm"
        BACKPACK_ARCH="arm"
        ;;
    *)
        XRAY_BIN="xray-linux-${PLATFORM}"
        MTG_BIN="mtg-linux-${PLATFORM}"
        BACKPACK_ARCH="${PLATFORM}"
        ;;
esac
# BackPack runs the BackPack tunnels unmodified; the panel writes its configs for these two
# releases. 2.x dropped engines saved tunnels run on, so 1.8.5 stays beside it.
BACKPACK_VER="v1.8.5"
BACKPACK2_VER="v2.1.0"
mkdir -p build/bin
cd build/bin
curl -sfLRO "https://github.com/XTLS/Xray-core/releases/download/${XRAY_VER}/Xray-linux-${XRAY_ZIP}.zip"
check_sha256 "Xray-linux-${XRAY_ZIP}.zip" "${XRAY_SHA256}"
unzip "Xray-linux-${XRAY_ZIP}.zip"
rm -f "Xray-linux-${XRAY_ZIP}.zip" geoip.dat geosite.dat
mv xray "${XRAY_BIN}"
# mtg-multi (MTProto sidecar) ships prebuilt release binaries for every target
# we package, so download and unpack the matching one instead of compiling.
MTG_PKG="mtg-multi-${MTG_MULTI_VER#v}-linux-${PLATFORM}"
curl -sfLRO "https://github.com/mhsanaei/mtg-multi/releases/download/${MTG_MULTI_VER}/${MTG_PKG}.tar.gz"
check_sha256 "${MTG_PKG}.tar.gz" "${MTG_SHA256}"
tar -xzf "${MTG_PKG}.tar.gz"
mv "${MTG_PKG}/mtg-multi" "${MTG_BIN}"
rm -rf "${MTG_PKG}" "${MTG_PKG}.tar.gz"
chmod +x "${MTG_BIN}"
BACKPACK_PKG="backpack_linux_${PLATFORM}.tar.gz"
# fetch_backpack VERSION FILE: that release's program as FILE, refused unless it matches the published sum.
fetch_backpack() {
    curl -sfLRO "https://github.com/AminMGMT/BackPack/releases/download/$1/${BACKPACK_PKG}"
    curl -sfLRo backpack.sums "https://github.com/AminMGMT/BackPack/releases/download/$1/SHA256SUMS"
    grep -E "[[:space:]]\*?${BACKPACK_PKG}\$" backpack.sums | sha256sum -c - >/dev/null || {
        echo "DockerInit: BackPack $1's ${BACKPACK_PKG} does not match its published checksum" >&2
        exit 1
    }
    tar -xzf "${BACKPACK_PKG}" backpack
    mv backpack "$2"
    chmod +x "$2"
    rm -f "${BACKPACK_PKG}" backpack.sums
}
fetch_backpack "${BACKPACK_VER}" "backpack-linux-${BACKPACK_ARCH}"
fetch_backpack "${BACKPACK2_VER}" "backpack2-linux-${BACKPACK_ARCH}"
# The geo databases are rebuilt several times a day, so no sum can be pinned here; each is checked
# against the .sha256sum its own release publishes, the way the panel's geofile update checks them.
# geofile_release REPO: the tag REPO's latest release is, read once so every file comes from it.
geofile_release() {
    url=$(curl -sf -o /dev/null -w '%{redirect_url}' "https://github.com/$1/releases/latest/download/geoip.dat")
    tag=${url#"https://github.com/$1/releases/download/"}
    tag=${tag%/geoip.dat}
    case $tag in
        "" | */* | "$url")
            echo "DockerInit: could not resolve $1's latest release" >&2
            exit 1
            ;;
    esac
    echo "$tag"
}
# fetch_geofile REPO TAG ASSET FILE: that release's ASSET as FILE, refused unless it matches the release's sum.
fetch_geofile() {
    base="https://github.com/$1/releases/download/$2/$3"
    curl -sfLRo "$4" "$base"
    curl -sfLRo "$4.sha256sum" "$base.sha256sum"
    want=$(awk -v asset="$3" '{ n = $2; sub(/^\*/, "", n); sub(/.*\//, "", n) } NF == 2 && n == asset { print tolower($1); exit }' "$4.sha256sum")
    rm -f "$4.sha256sum"
    if [ "${#want}" -ne 64 ]; then
        echo "DockerInit: $1 $2 publishes no SHA-256 for $3" >&2
        exit 1
    fi
    check_sha256 "$4" "$want"
}
for repo in Loyalsoldier/v2ray-rules-dat chocolate4u/Iran-v2ray-rules runetfreedom/russia-v2ray-rules-dat; do
    tag=$(geofile_release "$repo")
    case $repo in
        Loyalsoldier/*) suffix="" ;;
        chocolate4u/*) suffix="_IR" ;;
        runetfreedom/*) suffix="_RU" ;;
    esac
    fetch_geofile "$repo" "$tag" geoip.dat "geoip${suffix}.dat"
    fetch_geofile "$repo" "$tag" geosite.dat "geosite${suffix}.dat"
done
cd ../../
