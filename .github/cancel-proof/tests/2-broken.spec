[ "$GITHUB_RUN_ATTEMPT" = 1 ] || exit 0
set -- "${BROKEN_AFTER:-600}"
. ./wait.sh
exit 1
