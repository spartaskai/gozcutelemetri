#!/bin/sh
# Collects the license files of everything that is built into the program: licenses.sh <directory>.
# Input: one "name directory" per line. A part without a license file is an error.
set -eu
out=$1
parts=0
while read -r name dir; do
	mkdir -p "$out/$name"
	find "$dir" -maxdepth 1 -type f \( -iname 'licen[sc]e*' -o -iname 'copying*' -o -iname 'notice*' \) \
		-exec cp {} "$out/$name/" \;
	if [ -z "$(ls "$out/$name")" ]; then
		echo "no license file: $name" >&2
		exit 1
	fi
	parts=$((parts + 1))
done
if [ "$parts" -eq 0 ]; then
	echo "no parts given" >&2
	exit 1
fi
