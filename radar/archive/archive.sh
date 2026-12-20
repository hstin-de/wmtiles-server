#!/bin/sh
set -u
out=/archive
to=${COPY_TO:?COPY_TO: where the archive is copied to, user@host:path}
export RSYNC_RSH="ssh -i /ssh/id_ed25519 -o UserKnownHostsFile=/ssh/known_hosts -o BatchMode=yes"

keep() {
	product=$1 name=$2
	day=$(echo "$name" | sed -n 's/^composite_[A-Za-z]*_\([0-9]\{4\}\)\([0-9]\{2\}\)\([0-9]\{2\}\)_.*/\1\/\2\/\3/p')
	target=$out/$product/$day/$name.zst
	[ -e "$target" ] && return 0
	work=$(mktemp -d "$out/.work.XXXXXX")
	if curl -fsS --retry 3 -o "$work/file" "https://opendata.dwd.de/weather/radar/composite/$product/$name" && pack "$product" "$work"; then
		mkdir -p "$out/$product/$day"
		mv "$work/packed" "$target"
		echo "$name"
	else
		echo "$name failed, again in a minute" >&2
	fi
	rm -rf "$work"
}

pack() {
	product=$1 work=$2
	if [ "$product" != wn ]; then
		h5repack -f NONE "$work/file" "$work/raw" && zstd -q -19 -T2 "$work/raw" -o "$work/packed"
		return
	fi
	mkdir "$work/members" && tar xf "$work/file" -C "$work/members" || return 1
	for m in "$work"/members/*; do
		h5repack -f NONE "$m" "$m.raw" && mv "$m.raw" "$m" || return 1
	done
	(cd "$work/members" && ls | sort | tar cf - -T -) | zstd -q -19 --long=27 -T2 -o "$work/packed"
}

copy() {
	rsync -a --exclude="/.work.*" "$out/" "$to" || return
	old=$(mktemp)
	(cd "$out" && find . -type f -name '*.zst' -mmin +3600) >"$old"
	rsync -a --files-from="$old" "$out/" "$to" && (cd "$out" && xargs rm -f <"$old")
	rm -f "$old"
	find "$out"/* -mindepth 1 -type d -empty -delete 2>/dev/null || :
}

rm -rf "$out"/.work.*
while true; do
	copy || echo "copying to $to failed, again in a minute" >&2
	sleep 60
done &

while true; do
	for product in hx wn vii hymecng; do
		curl -fsS "https://opendata.dwd.de/weather/radar/composite/$product/" |
			grep -o "composite_[A-Za-z]*_[0-9]\{8\}_[0-9]\{4\}[-._a-z0-9]*" | sed "s/^/$product /"
	done | sort -u | sort -t_ -k3,4 |
		while read -r product name; do keep "$product" "$name"; done
	sleep 60
done
