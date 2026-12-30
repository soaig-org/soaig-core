#!/bin/sh
# Prints the texts of the licenses of what is linked in a program: most of them must
# go with each copy. The builds put them next to the programs.
#
#   licenses/collect.sh go PACKAGE...
#   licenses/collect.sh rust FOLDER...    the folders of the crates
#   licenses/collect.sh pod FOLDER        the documentation of OpenResty
#   licenses/collect.sh texts NAME...     the files of licenses/texts
set -eu
texts=$(cd "$(dirname "$0")" && pwd)/texts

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
  echo "$1 has no text of its license: add it in licenses/texts" >&2
  exit 1
}

go_modules() {
  text "The Go standard library" "$(go env GOROOT)/LICENSE"
  modules=$(go list -deps -f '{{with .Module}}{{if not .Main}}{{.Path}} {{.Version}} {{.Dir}}{{end}}{{end}}' "$@")
  printf '%s\n' "$modules" | LC_ALL=C sort -u | while read -r name version path; do
    folder "$name $version" "$path" || missing "$name"
  done
}

crates() {
  # Without its tags, the list that comes with the compiler is a text like the others.
  printf '\n================ The Rust standard library\n\n'
  sed -e 's/<[^>]*>//g' -e 's/&lt;/</g' -e 's/&gt;/>/g' -e 's/&quot;/"/g' -e 's/&amp;/\&/g' \
    "$(rustc --print sysroot)/share/doc/rust/COPYRIGHT-library.html" | grep -v '^[[:space:]]*$'
  text "musl, the C library of the programs in Rust" "$texts/musl.txt"
  trees=$(for crate in "$@"; do
    (cd "$crate" && cargo tree --locked --edges normal --prefix none --format '{p}') || exit 1
  done)
  printf '%s\n' "$trees" | sed 's/ (.*//' | LC_ALL=C sort -u | while read -r name version; do
    case $name in soaig-*) continue ;; esac
    path=$(find "${CARGO_HOME:-$HOME/.cargo}/registry/src" -mindepth 2 -maxdepth 2 -name "$name-${version#v}")
    case $name in
      # Their packages do not hold the text of their repository.
      jaq-*) text "$name $version" "$texts/jaq.txt" ;;
      *) folder "$name $version" "$path" || missing "$name" ;;
    esac
    # Its detection of injections is a port of this library.
    [ "$name" != zentinel-modsec ] || text "libinjection, in $name" "$texts/libinjection.txt"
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
  rust) crates "$@" ;;
  pod) pods "$@" ;;
  texts) for name in "$@"; do text "$name" "$texts/$name.txt"; done ;;
  *) echo "Usage: licenses/collect.sh go|rust|pod|texts ..." >&2; exit 2 ;;
esac
