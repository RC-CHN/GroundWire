#!/usr/bin/env bash
# Bundle the pinned Linux engine and Python with a clean tree of the local control service.
set -euo pipefail
cd "$(dirname "$0")/../.."
root=$PWD
src=$root/references/Moltskin-Browser
name=groundwire-browser-linux-amd64
out=${BROWSER_OUT:-"$root/bin"}
runtime=Moltskin-1.0.8-Linux-x64
sha=5dbc3e687fbf00ade9ccc51af8519a9e042e77b07dcb568fbdb90303c95955df
url="https://github.com/yushui2022/Moltskin-Browser/releases/download/v1.0.8/$runtime.tar.gz"

if [[ "$(uname -sm)" != "Linux x86_64" ]]; then
    echo "Build on Linux x86_64" >&2
    exit 1
fi
if ! test -f "$src/uv.lock"; then
    echo "Missing references/Moltskin-Browser checkout. See docs/browser.md" >&2
    exit 1
fi
mkdir -p "$out"
out=$(realpath "$out")
if [[ -e "$out/$name" ]]; then
    echo "Bundle already exists. Set BROWSER_OUT to a new directory to rebuild." >&2
    exit 1
fi
tmp=$(mktemp -d "$out/.build-browser.XXXXXXXX")
trap 'rm -rf -- "$tmp"' EXIT
bundle="$tmp/$name"
mkdir -p "$bundle/app"
archive="$tmp/$runtime.tar.gz"
if [[ -n "${MOLTSKIN_ARCHIVE:-}" ]]; then
    archive=$(realpath "$MOLTSKIN_ARCHIVE")
else
    curl --fail --silent --show-error --location --proto '=https' --proto-redir '=https' \
        --retry 2 --connect-timeout 15 --max-time 900 "$url" -o "$archive"
fi
printf '%s  %s\n' "$sha" "$archive" | sha256sum --check -
tar --no-same-owner -xzf "$archive" --strip-components=1 -C "$bundle" \
    --exclude='*/site-packages' "$runtime/browser" "$runtime/python"
rev=$(git -C "$src" rev-parse HEAD)
git -C "$src" archive "$rev" -- moltskin web run.py LICENSE NOTICE TRADEMARK.md \
    pyproject.toml uv.lock skills chromium platforms ':!chromium/patches' | tar -xf - -C "$bundle/app"
py="$bundle/python/bin/python3.12"
(
    cd "$bundle/app"
    uv export --frozen --no-dev --no-emit-project --no-header > requirements.lock
    uv pip install --quiet --require-hashes --no-deps --no-compile-bytecode --only-binary :all: --link-mode copy \
        --python "$py" --target "$bundle/python/lib/python3.12/site-packages" -r requirements.lock
    uv pip check --python "$py"
)
cp "$root/packaging/browser/"{start,service.py} "$bundle/"
cp "$root/internal/web/results.json" "$bundle/"
cp "$root/LICENSE" "$bundle/LICENSE.groundwire"
if [[ -f "$root/docs/browser.md" ]]; then cp "$root/docs/browser.md" "$bundle/README.md"; fi
chmod 755 "$bundle/start"
{
    echo "moltskin_source=$rev"
    echo "linux_runtime=$url"
    echo "runtime_sha256=$sha"
    echo "chromium=$("$bundle/browser/chrome" --version)"
    echo "python=$("$py" -IB --version)"
} > "$bundle/BUILD.txt"
cat "$bundle/BUILD.txt"
tar --sort=name --mtime='@0' --owner=0 --group=0 --numeric-owner -C "$tmp" -cf - "$name" \
    | gzip -n -3 > "$tmp/$name.tar.gz"
mv "$tmp/$name.tar.gz" "$bundle" "$out/"
cd "$out"
sha256sum "$name.tar.gz" > "$name.tar.gz.sha256"
cat "$name.tar.gz.sha256"
