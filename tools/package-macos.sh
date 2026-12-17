#!/bin/bash
set -euo pipefail
shopt -s nullglob dotglob

mode=$1
root=$PWD
version=$(plutil -extract version raw mygo.json)
identity=$(plutil -extract macos.signingIdentity raw mygo.json)
output="$root/build"
descriptor=runtime-package.json
archive=finewine-runtime.tar.gz
helper=internal/download/assets/pinion-hpatch
bootstrap=internal/launch/assets/endfield-bootstrap.exe
bundled=false

fail() { echo "$*" >&2; exit 1; }

check_light() {
    local base=$1 dir="$1/runtime"
    local files=("$dir"/*)
    [[ -d "$dir" && ! -L "$dir" && ${#files[@]} == 1 && -f "$dir/$descriptor" && ! -L "$dir/$descriptor" ]] ||
        fail "Expected only $dir/$descriptor. Move any legacy runtime archive outside resources."
    local extra
    extra=$(find "$base" \( -name '*.tar.gz' -o -name '*.tar' -o -name '*.tgz' -o -name .local -o -name .cindy-worktrees \) -print)
    [[ -z "$extra" ]] || fail "Unexpected archive or private directory in $base"
    go run ./internal/wine/packagecmd -verify-descriptor "$dir/$descriptor"
    cmp "resources/runtime/$descriptor" "$dir/$descriptor"
}

verify_signature() {
    local info
    codesign --verify --deep --strict --verbose=2 "$1"
    info=$(codesign -dv --verbose=4 "$1" 2>&1)
    [[ "$info" == *"Authority=$identity"* && "$info" == *"Timestamp="* ]] ||
        fail "Missing Developer ID or secure timestamp on $1"
    [[ "$info" == *"(runtime)"* ]] || fail "Missing Hardened Runtime on $1"
}

case "$mode" in
    verify) check_light resources; exit 0 ;;
    dev-check) check_light ".mygo/dev/darwin-arm64/Pinion Dev.app/Contents/Resources"; exit 0 ;;
    build-bundled|release-bundled)
        [[ ${RUNTIME_SOURCE:-} == /* ]] || fail "Set RUNTIME_SOURCE to an absolute FineWine directory"
        bundled=true
        output="$output/bundled"
        ;;
    build|release|notarize) ;;
    *) fail "Unknown packaging mode" ;;
esac

dest="$output/darwin-arm64"
app="$dest/Pinion.app"
dmg="Pinion $version arm64.dmg"
resources="$app/Contents/Resources"

checksums() (
    cd "$dest"
    shasum -a 256 "$dmg" > SHA256SUMS
    shasum -a 256 -c SHA256SUMS
)

check_image() {
    verify_signature "$dest/$dmg"
    if ! $bundled; then
        [[ $(stat -f %z "$dest/$dmg") -lt 30000000 ]] || fail "DMG must be smaller than 30 MB"
    fi
}

if [[ "$mode" == notarize ]]; then
    : "${NOTARY_PROFILE:?Set NOTARY_PROFILE to a notarytool keychain profile}"
    check_light "$resources"
    verify_signature "$app"
    check_image
    (cd "$dest" && shasum -a 256 -c SHA256SUMS)
    result=$(xcrun notarytool submit "$dest/$dmg" --keychain-profile "$NOTARY_PROFILE" --wait --output-format json)
    printf '%s\n' "$result"
    status=$(printf '%s' "$result" | plutil -extract status raw -)
    [[ "$status" == Accepted ]] || fail "Notarization was not accepted"
    xcrun stapler staple "$dest/$dmg"
    xcrun stapler validate "$dest/$dmg"
    spctl -a -vv -t open --context context:primary-signature "$dest/$dmg"
    verify_signature "$app"
    check_image
    checksums
    exit 0
fi

source_tree=$root
if $bundled; then
    mkdir -p "$root/build"
    source_tree=$(mktemp -d "$root/build/.stage.XXXXXXXX")
    trap 'rm -rf "$source_tree"' EXIT
    # Only tracked build inputs, plus the generated Mach-O helper.
    git ls-files -z -- ':(glob)*.go' 'internal/*.go' go.mod go.sum mygo.json assets resources \
        ':(exclude)resources/runtime' internal/app/fonts internal/app/icons internal/app/artwork "$bootstrap" |
        tar --no-mac-metadata -cf - --null -T - | tar -xf - -C "$source_tree"
    mkdir -p "$source_tree/internal/download/assets" "$source_tree/resources/runtime"
    cp "$helper" "$source_tree/$helper"
    go run ./internal/wine/packagecmd -source "$RUNTIME_SOURCE" -output "$source_tree/resources/runtime"
fi

codesign --force --options runtime --timestamp --sign "$identity" "$source_tree/$helper"
verify_signature "$source_tree/$helper"
file "$source_tree/$bootstrap" | grep 'PE32+ executable.*x86-64'
args=(-platform darwin/arm64 -skip-notarize -o "$output")
if [[ "$mode" == build* ]]; then args+=(-skip-dmg); fi
(cd "$source_tree" && go tool mygo build "${args[@]}")
verify_signature "$app"
if $bundled; then
    cmp "$source_tree/resources/runtime/$descriptor" "$resources/runtime/$descriptor"
    cmp "$source_tree/resources/runtime/$archive" "$resources/runtime/$archive"
else
    check_light "$resources"
fi
if [[ "$mode" == release* ]]; then
    # MyGo v0.5.5 timestamps the image but sets the runtime flag only on the app.
    codesign --force --options runtime --timestamp --sign "$identity" "$dest/$dmg"
    check_image
    checksums
fi
