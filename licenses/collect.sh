#!/bin/sh
# Prints the texts of the licenses of what is linked in a program: most of them must
# go with each copy. The builds put them next to the programs.
#
#   licenses/collect.sh go PACKAGE...
#   licenses/collect.sh pod FOLDER        the documentation of OpenResty
set -eu

# text NAME FILE: one text, below the name of what it covers.
text() {
  printf '\n%s\n%s\n\n' "================ $1" "$(basename "$2")"
  cat "$2"
}

# folder NAME FOLDER: the texts of a dependency, with the ones of the code that it copied.
# When there is a choice, MIT is the shortest, and no text of the GPL is needed.
folder() {
  files=$(find "$2" -type f \( -iname 'licen[sc]e*' -o -iname 'copying*' -o -iname 'notice*' \) \
    ! -name '*.go' ! -name '*.rs' ! -iname '*gpl*' ! -path '*/testdata/*' | LC_ALL=C sort)
  case $files in
    */LICENSE-MIT*) files=$(printf '%s\n' "$files" | grep -v -e '/LICENSE-APACHE' -e '/LICENSE-Apache') ;;
  esac
  [ -n "$files" ] || return 1
  printf '%s\n' "$files" | while read -r file; do text "$1" "$file"; done
}

missing() {
  echo "$1 has no text of its license" >&2
  exit 1
}

go_modules() {
  text "The Go standard library" "$(go env GOROOT)/LICENSE"
  modules=$(go list -deps -f '{{with .Module}}{{if not .Main}}{{.Path}} {{.Version}} {{.Dir}}{{end}}{{end}}' "$@")
  printf '%s\n' "$modules" | LC_ALL=C sort -u | while read -r name version path; do
    folder "$name $version" "$path" || missing "$name"
  done
}

# The Lua libraries and the modules of OpenResty only have their license in their
# documentation. The one of nginx, of LuaJIT and of PCRE2 is in COPYRIGHT.
pods() {
  for path in "$1"/*; do
    name=${path##*/}
    [ -f "$path/$name.pod" ] || continue
    printf '\n================ %s\n\n' "$name"
    awk '/^=head1/ { wanted = /[Cc]opyright|[Ll]icense/ } wanted && !/^=/ && (NF || last) { print; last = NF }' "$path/$name.pod" \
      | sed -e 's/E<lt>/</g' -e 's/E<gt>/>/g'
  done
}

language=$1
shift
case $language in
  go) go_modules "$@" ;;
  pod) pods "$@" ;;
  *) echo "Usage: licenses/collect.sh go|pod ..." >&2; exit 2 ;;
esac
