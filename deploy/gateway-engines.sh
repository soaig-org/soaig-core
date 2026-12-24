#!/bin/sh
# Runs the programs of the plugins beside nginx. Each line of the standard input lists the
# ones of the active configuration: "<plugin>-<version> <folder>", again and again. The
# others take no memory.
#
#   soaig-engines FOLDER    where the sockets go
set -eu
run=$1
# Seconds for the workers to change configuration, and to end their requests.
delay=30
pids=$run/engines.pid
rm -rf "$pids"
mkdir "$pids"

# keep ID FOLDER: runs a program, again when it ends. It only computes: under load, the
# gateway comes first.
keep() {
  trap 'kill "$program" 2> /dev/null; exit' TERM
  while true; do
    nice -n 5 "$2/engine" "$run/$1.sock" &
    program=$!
    wait "$program" || true
    sleep 1
  done
}

start() {
  while [ $# -ge 2 ]; do
    if [ ! -e "$pids/$1" ]; then
      keep "$1" "$2" &
      echo $! > "$pids/$1"
    fi
    shift 2
  done
}

stop_unused() {
  for file in "$pids"/*; do
    id=${file##*/}
    case " $wanted " in
      *" $id "*) ;;
      *)
        [ ! -e "$file" ] || kill "$(cat "$file")" 2> /dev/null || true
        rm -f "$file" "$run/$id.sock"
        ;;
    esac
  done
}

wanted=
while true; do
  # busybox has -t, which POSIX leaves out.
  # shellcheck disable=SC3045
  if read -r -t "$delay" line; then
    wanted=$line
    # shellcheck disable=SC2086
    start $wanted
  else
    stop_unused
  fi
done
