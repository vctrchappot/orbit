# Runs one job with a single-use runner configuration, then exits.
config="$ORBIT_JITCONFIG"
unset ORBIT_JITCONFIG
cd "${RUNNER_HOME:-/home/runner}" || exit 1

# Step output is not printed by the runner. It writes it to page files which it
# deletes after upload, so each is followed as soon as it appears. This relies on
# runner internals and may miss very short steps; GitHub has the complete log.
follow() {
  seen=" "
  while :; do
    for page in _diag/pages/*.log; do
      [ -e "$page" ] || continue
      case "$seen" in
        *" $page "*) ;;
        *)
          seen="$seen$page "
          tail -n +1 -f "$page" 2>/dev/null &
          ;;
      esac
    done
    sleep 0.1
  done
}

follow &
follower=$!
./run.sh --jitconfig "$config"
code=$?
sleep 1
pkill -P "$follower" 2>/dev/null
kill "$follower" 2>/dev/null
wait "$follower" 2>/dev/null
exit "$code"
