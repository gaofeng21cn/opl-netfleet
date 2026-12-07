#!/bin/sh
set -eu

resources=$1
version=$2
case "$version" in ''|*[!a-zA-Z0-9_]*) exit 1 ;; esac
modules="$resources/netfleet/$version"
mkdir -p "$modules"
mv "$resources/netfleet/api.js" "$modules/api.js"
mv "$resources/netfleet/app" "$modules/app"
sed -e "s/require netfleet\./require netfleet.$version./g" \
	-e "s|netfleet/app/entry\.js|netfleet/$version/app/entry.js|g" \
	"$resources/view/netfleet/overview.js" >"$resources/view/netfleet/overview-$version.js"
rm "$resources/view/netfleet/overview.js"
chmod 0755 "$modules"
find "$modules" -type d -exec chmod 0755 {} +
find "$modules" -type f -exec chmod 0644 {} +
chmod 0644 "$resources/view/netfleet/overview-$version.js"
