#!/bin/sh
# Copies the rules that the engine reads into a folder: the ones of the Go module, so
# that Coraza has the same version in reference/.
#
#   waf/rules.sh FOLDER
set -eu
folder=$1
here=$(cd "$(dirname "$0")" && pwd)
module=$(cd "$here" && go list -m -f '{{.Dir}}' github.com/corazawaf/coraza-coreruleset/v4)
mkdir -p "$folder"
cp -r "$module/rules/@owasp_crs" "$module/rules/@crs-setup.conf.example" "$module/rules/LICENSE" "$here/unicode.mapping" "$folder/"
chmod -R u+w "$folder"
