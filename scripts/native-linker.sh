#!/bin/sh
# Go chooses a C++ external linker if any package includes C++. DuckDB's
# Darwin bindings already supply -lc++, so clang++ would add it a second time.
# Choose from actual link inputs, not the package name: GDAL-only tests still
# need the C++ driver's implicit runtime.
#
# godal and internal/gdalmd both resolve GDAL through pkg-config, so -lgdal
# reaches the link line once per package. Pass it once. No linker warnings are
# suppressed.
set -eu
driver="${NEOSRV_LINK_CXX:-clang++}"
seen_gdal=0
remaining=$#
while [ "$remaining" -gt 0 ]; do
  argument=$1
  shift
  remaining=$((remaining - 1))
  case "$argument" in
    -lc++|-lstdc++|*/libc++.dylib|*/libc++.1.dylib|*/libstdc++.so*)
      driver="${NEOSRV_LINK_CC:-clang}" ;;
    -lgdal)
      if [ "$seen_gdal" -eq 1 ]; then
        continue
      fi
      seen_gdal=1 ;;
  esac
  set -- "$@" "$argument"
done
exec "$driver" "$@"
