#!/bin/sh
set -eu
bin=$(cd "$(dirname "$1")" && pwd)/$(basename "$1")
d=$(mktemp -d)
trap 'rm -rf "$d"' EXIT
git -C "$d" init -q --object-format=sha1
printf 'available = 3\nreserved = 1\n' > "$d/plants.txt"
git -C "$d" add plants.txt
git -C "$d" -c user.name=Demo -c user.email=demo@example.invalid commit -qm demo
rev=$(git -C "$d" rev-parse HEAD)
report() {
 printf '{"revision":"%s","requirement":"Return a plant to available inventory on cancellation","assessment":"%s","references":[{"path":"plants.txt","start":1,"end":1,"text":"%s"}]}\n' "$rev" "$1" "$2" > "$d/report.json"
}
check() {
 code=0
 "$bin" validate "$d" "$rev" "$d/report.json" || code=$?
 printf 'exit=%s expected=%s\n' "$code" "$1"
 test "$code" = "$1"
}
echo 'Exact quote:'
report NEXT_CHECK 'available = 3'
check 0
echo 'Wrong quote:'
report NEXT_CHECK 'available = 4'
check 1
echo 'Truthful quote, insufficient semantic evidence:'
report SCOPED_SUFFICIENT 'available = 3'
check 0
echo 'The inventory line does not establish cancellation behavior. A proposed before/after check was not executed.'
