results=$1
shift
bad=0
[ -z "$DEAF" ] || trap ':' INT TERM
for f in "$@"; do
  begun=$(date +%s)
  if sh "$f"; then verdict=; else bad=1 verdict='<failure message="broken in the first attempt"/>'; fi
  printf '<testsuites><testsuite name="%s" file="%s"><testcase name="works" file="%s" time="%s">%s</testcase></testsuite></testsuites>\n' \
    "$f" "$f" "$f" "$(($(date +%s) - begun))" "$verdict" > "$results/$(basename "$f" .spec).xml"
done
exit $bad
