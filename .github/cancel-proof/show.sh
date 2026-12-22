date -u +"now %T.%3N"
cat .vtc/heard 2>/dev/null
cd "$1" || exit 0
for f in *; do
  date -u -r "$f" +"$f written at %T.%3N"
done
[ ! -s record.json ] || cat record.json
[ ! -s results.json ] || python3 -c 'import json; r = json.load(open("results.json")); print("ended:", [s["path"] for s in r["specs"]]); print("not_run:", json.dumps(r.get("not_run"), indent=1)); print("problems:", r.get("problems"))' || true
tail -n 3 progress.ndjson
