heard() {
  date -u +"the running spec heard $1 at %T.%3N" >> .vtc/heard
  [ -n "$DEAF" ] || exit 1
}
trap 'heard SIGINT' INT
trap 'heard SIGTERM' TERM
left=$1
while [ "$left" -gt 0 ]; do
  sleep 1
  left=$((left - 1))
done
