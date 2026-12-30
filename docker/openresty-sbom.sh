#!/bin/sh
# Prints the SBOM of OpenResty, in CycloneDX: the libraries and the modules that a scanner
# does not recognize in its files. Runs in the image of OpenResty, whose documentation has
# a folder for each part, with its version.
#
#   docker/openresty-sbom.sh FOLDER_OF_LUA_RESTY_HTTP
set -eu
cd /usr/local/openresty

# Lines such as "name-version". nginx names the modules that it was built with, and the
# documentation also has those that it was not.
parts() {
  nginx/sbin/nginx -v 2>&1 | sed 's|.*/|openresty-|'
  nginx/sbin/nginx -V 2>&1 | grep -o 'add-module=[^ ]*' | sed 's|.*/||'
  echo "pcre2-$(sed -n 's/^Version: //p' pcre2/lib/pkgconfig/libpcre2-8.pc)"
  # The interpreter of Lua and the parser of rds are only there as documentation.
  find pod -mindepth 1 -maxdepth 1 \( -name 'lua-*' -o -name 'luajit-*-*' \) \
    ! -name 'lua-5*' ! -name 'lua-rds-*' ! -name '*-module-*' | sed 's|.*/||'
  echo "lua-resty-http-$(sed -n "s/.*_VERSION = '\([^']*\)'.*/\1/p" "$1/http.lua")"
}

parts "$1" | LC_ALL=C sort | awk '
  BEGIN { print "{\"bomFormat\": \"CycloneDX\", \"specVersion\": \"1.6\", \"version\": 1, \"components\": [" }
  !match($0, /-[0-9][^-]*(-[0-9]+)?$/) { print "No version: " $0 > "/dev/stderr"; exit failed = 1 }
  {
    name = substr($0, 1, RSTART - 1)
    version = substr($0, RSTART + 1)
    printf "%s  {\"type\": \"library\", \"name\": \"%s\", \"version\": \"%s\", \"purl\": \"pkg:generic/%s@%s\"}", \
      (NR > 1 ? ",\n" : ""), name, version, name, version
  }
  END { if (failed) exit 1; print "\n]}" }'
