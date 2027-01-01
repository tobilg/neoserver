# Third-party licenses and notices

neoserver itself is distributed under the [MIT License](LICENSE). It is built
from, and distributed alongside, third-party software under its own terms. This
file records what is redistributed and the attributions those licenses require.

Two artifacts carry third-party code:

- **The `neoserver` binary** statically links its Go dependencies and a prebuilt
  DuckDB library.
- **The container image** adds the GDAL runtime, its operating-system packages,
  and pre-downloaded DuckDB spatial/httpfs extensions.

## Required attributions

### FreeType

`github.com/golang/freetype`, reached through the 2D renderer used for WMS and
raster tiles, is offered under a choice of two licenses. neoserver takes the
FreeType License, which requires this notice:

> Portions of this software are copyright © The FreeType Project
> (www.freetype.org). All rights reserved.

### Apache License 2.0 notices

Section 4(d) of the Apache License requires the notices below to travel with the
distribution. They are reproduced from the NOTICE files of the Apache-licensed
modules linked into the binary.

```
AWS SDK for Go
Copyright 2015 Amazon.com, Inc. or its affiliates. All Rights Reserved.
Copyright 2014-2015 Stripe, Inc.
```

```
Copyright Amazon.com, Inc. or its affiliates. All Rights Reserved.
```

```
CoreOS Project
Copyright 2014 CoreOS, Inc

This product includes software developed at CoreOS, Inc.
(http://www.coreos.com/).
```

```
Copyright 2015-2025 go-swagger maintainers

This software library, github.com/go-openapi/jsonpointer, includes software
developed by the go-swagger and go-openapi maintainers ("go-swagger
maintainers").
```

```
Copyright 2011-2016 Canonical Ltd.

Licensed under the Apache License, Version 2.0 (the "License").
```

```
Copyright 2014 gRPC authors.

Licensed under the Apache License, Version 2.0 (the "License").
```

### DuckDB

The encrypted catalog, the DuckDB data source and several operational databases
use DuckDB, which reaches the binary as a prebuilt static library in the
platform-specific `github.com/duckdb/duckdb-go-bindings` module. It is therefore
redistributed inside the native binary as well as the image.

> Copyright 2018-2025 Stichting DuckDB Foundation, MIT License.

### OGC test fixture

`testing/fixtures/raster/rectified-grid-coverage.tif` is redistributed unmodified
from the OGC WCS 2.0 executable test suite, Copyright 2014 Open Geospatial
Consortium, Apache License 2.0. See
[its README](testing/fixtures/raster/README.md).

## Container image

The native builder uses the official GDAL image, pinned by digest in the
[Dockerfile](Dockerfile):

```
ghcr.io/osgeo/gdal:ubuntu-full-3.13.3
sha256:2dd0f81ef927ff4c3d4dbe4f73c029dc86d4073974c0564f8e196f6e1412e2e0
```

The runtime is digest-pinned Ubuntu 26.04 with the packages required by those
libraries, including GEOS, NetCDF, HDF5, libtiff, SQLite, cURL, expat and zlib.
It dynamically links those libraries and preserves their package metadata and
copyright files. Their licenses include LGPL and other terms beyond neoserver's
MIT license. The image contains no GPL-licensed libraries: GDAL's PDF plugin,
which would bring in poppler, is excluded, and neoserver writes PDFs itself.

Five libraries copied from OSGeo are built outside dpkg: `libgdal.so.39`,
`libinternalproj.so.25`, `libjxl.so.0.13`, `libjxl_cms.so.0.13` and `libQB3.so`.
Their file checksums and ownership records appear in
`/usr/share/neoserver/runtime-libraries.json`; their notices are under
`/usr/share/doc/neoserver/native/`. Package-based vulnerability scans do not
inventory these builds.

The build downloads unmodified signed DuckDB 1.5.5 `spatial` and `httpfs`
extensions. The spatial extension statically includes GEOS 3.14.1 (LGPL 2.1),
GDAL 3.8.5 and PROJ 9.1.1; httpfs includes its own HTTP/TLS dependencies.
[Extension notices and upstream references](third_party/duckdb/README.md) record
their exact revisions and dependency licenses. Full notices accompany the
binaries at `/usr/share/doc/neoserver/duckdb/`. The scanner does not identify
these statically linked dependencies through dpkg. No extension source archive
is packaged or published by neoserver.

**The authoritative texts are the ones inside the image**, under
`/usr/share/doc/<package>/copyright`, because they match the exact package
versions shipped. Enumerate them from the built image rather than from this
file:

```sh
docker run --rm --entrypoint sh <image> -c \
  'for c in /usr/share/doc/*/copyright; do echo "== ${c}"; cat "$c"; done' \
  > image-copyright.txt
```

The release-candidate workflow exports a CycloneDX SBOM, checks its coverage of
installed packages, and attaches it with the extracted copyright texts. Review
those artifacts before publishing, as
[Releasing](docs/releasing.md) requires.

## Go dependencies

Every module below is linked into the `neoserver` binary. Licenses are detected
from each module's own license file in the Go module cache; the full texts ship
with the modules and are reproduced in the source of each dependency.

Regenerate this table after changing dependencies:

```sh
node scripts/third-party-licenses.mjs           # rewrite
node scripts/third-party-licenses.mjs --check   # fail if stale
```

<!-- BEGIN GENERATED GO MODULES -->

Generated by `node scripts/third-party-licenses.mjs` from the 91 modules linked into `./cmd/neoserver` for the linux/amd64 release target. "NOTICE" marks a module shipping its own NOTICE file, whose contents are reproduced above. A native build for another platform substitutes the matching `duckdb-go-bindings` module, which carries the same MIT license.

| Module | Version | License | NOTICE |
| --- | --- | --- | --- |
| `github.com/airbusgeo/godal` | v0.0.18 | Apache-2.0 |  |
| `github.com/aws/aws-sdk-go-v2` | v1.42.1 | Apache-2.0 | yes |
| `github.com/aws/aws-sdk-go-v2/aws/protocol/eventstream` | v1.7.14 | Apache-2.0 |  |
| `github.com/aws/aws-sdk-go-v2/config` | v1.32.29 | Apache-2.0 |  |
| `github.com/aws/aws-sdk-go-v2/credentials` | v1.19.28 | Apache-2.0 |  |
| `github.com/aws/aws-sdk-go-v2/feature/ec2/imds` | v1.18.30 | Apache-2.0 |  |
| `github.com/aws/aws-sdk-go-v2/internal/configsources` | v1.4.30 | Apache-2.0 |  |
| `github.com/aws/aws-sdk-go-v2/internal/endpoints/v2` | v2.7.30 | Apache-2.0 |  |
| `github.com/aws/aws-sdk-go-v2/internal/v4a` | v1.4.31 | Apache-2.0 |  |
| `github.com/aws/aws-sdk-go-v2/service/internal/accept-encoding` | v1.13.13 | Apache-2.0 |  |
| `github.com/aws/aws-sdk-go-v2/service/internal/checksum` | v1.9.23 | Apache-2.0 |  |
| `github.com/aws/aws-sdk-go-v2/service/internal/presigned-url` | v1.13.30 | Apache-2.0 |  |
| `github.com/aws/aws-sdk-go-v2/service/internal/s3shared` | v1.19.31 | Apache-2.0 |  |
| `github.com/aws/aws-sdk-go-v2/service/s3` | v1.105.0 | Apache-2.0 |  |
| `github.com/aws/aws-sdk-go-v2/service/signin` | v1.4.0 | Apache-2.0 |  |
| `github.com/aws/aws-sdk-go-v2/service/sso` | v1.32.0 | Apache-2.0 |  |
| `github.com/aws/aws-sdk-go-v2/service/ssooidc` | v1.37.0 | Apache-2.0 |  |
| `github.com/aws/aws-sdk-go-v2/service/sts` | v1.44.0 | Apache-2.0 |  |
| `github.com/aws/smithy-go` | v1.27.3 | Apache-2.0 | yes |
| `github.com/bmatcuk/doublestar/v4` | v4.6.1 | MIT |  |
| `github.com/casbin/casbin/v2` | v2.135.0 | Apache-2.0 |  |
| `github.com/casbin/govaluate` | v1.3.0 | MIT |  |
| `github.com/cenkalti/backoff/v5` | v5.0.3 | MIT |  |
| `github.com/cespare/xxhash/v2` | v2.3.0 | MIT |  |
| `github.com/coreos/go-oidc/v3` | v3.17.0 | Apache-2.0 | yes |
| `github.com/dgraph-io/ristretto/v2` | v2.3.0 | Apache-2.0 |  |
| `github.com/duckdb/duckdb-go-bindings` | v0.10505.0 | MIT |  |
| `github.com/duckdb/duckdb-go-bindings/lib/linux-amd64` | v0.10505.0 | MIT |  |
| `github.com/duckdb/duckdb-go/v2` | v2.10505.0 | MIT |  |
| `github.com/dustin/go-humanize` | v1.0.1 | MIT |  |
| `github.com/felixge/httpsnoop` | v1.1.0 | MIT |  |
| `github.com/fogleman/gg` | v1.3.0 | MIT |  |
| `github.com/fsnotify/fsnotify` | v1.9.0 | BSD-3-Clause |  |
| `github.com/getkin/kin-openapi` | v0.149.0 | MIT |  |
| `github.com/go-chi/chi/v5` | v5.3.0 | MIT |  |
| `github.com/go-chi/cors` | v1.2.2 | MIT |  |
| `github.com/go-jose/go-jose/v4` | v4.1.6 | Apache-2.0 |  |
| `github.com/go-logr/logr` | v1.4.4 | Apache-2.0 |  |
| `github.com/go-logr/stdr` | v1.2.2 | Apache-2.0 |  |
| `github.com/go-openapi/jsonpointer` | v1.0.0 | Apache-2.0 | yes |
| `github.com/go-viper/mapstructure/v2` | v2.5.0 | MIT |  |
| `github.com/gogo/protobuf` | v1.3.2 | BSD-3-Clause |  |
| `github.com/golang/freetype` | v0.0.0-20170609003504-e2365dfdc4a0 | FTL OR GPL-2.0-or-later |  |
| `github.com/google/uuid` | v1.6.0 | BSD-3-Clause |  |
| `github.com/grpc-ecosystem/grpc-gateway/v2` | v2.30.0 | BSD-3-Clause |  |
| `github.com/HugoSmits86/nativewebp` | v1.3.0 | MIT |  |
| `github.com/jackc/pgpassfile` | v1.0.0 | MIT |  |
| `github.com/jackc/pgservicefile` | v0.0.0-20240606120523-5a60cdf6a761 | MIT |  |
| `github.com/jackc/pgx/v5` | v5.9.2 | MIT |  |
| `github.com/jackc/puddle/v2` | v2.2.2 | MIT |  |
| `github.com/klauspost/compress` | v1.20.2 | Apache-2.0 |  |
| `github.com/mattn/go-sqlite3` | v1.14.55 | MIT |  |
| `github.com/oasdiff/yaml` | v0.1.1 | MIT |  |
| `github.com/oasdiff/yaml3` | v0.0.14 | Apache-2.0 | yes |
| `github.com/paulmach/orb` | v0.13.0 | MIT |  |
| `github.com/paulmach/protoscan` | v0.2.1 | MIT |  |
| `github.com/pelletier/go-toml/v2` | v2.2.4 | MIT |  |
| `github.com/pganalyze/pg_query_go/v6` | v6.2.2 | BSD-3-Clause |  |
| `github.com/sagikazarmark/locafero` | v0.11.0 | MIT |  |
| `github.com/santhosh-tekuri/jsonschema/v6` | v6.0.3 | Apache-2.0 |  |
| `github.com/sourcegraph/conc` | v0.3.1-0.20240121214520-5f936abd7ae8 | MIT |  |
| `github.com/spf13/afero` | v1.15.0 | Apache-2.0 |  |
| `github.com/spf13/cast` | v1.10.0 | MIT |  |
| `github.com/spf13/pflag` | v1.0.10 | BSD-3-Clause |  |
| `github.com/spf13/viper` | v1.21.0 | MIT |  |
| `github.com/subosito/gotenv` | v1.6.0 | MIT |  |
| `go.mongodb.org/mongo-driver/v2` | v2.5.0 | Apache-2.0 |  |
| `go.opentelemetry.io/auto/sdk` | v1.2.1 | Apache-2.0 |  |
| `go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp` | v0.70.0 | Apache-2.0 |  |
| `go.opentelemetry.io/otel` | v1.47.0 | Apache-2.0 |  |
| `go.opentelemetry.io/otel/exporters/otlp/otlpmetric/otlpmetrichttp` | v1.47.0 | Apache-2.0 |  |
| `go.opentelemetry.io/otel/exporters/otlp/otlptrace` | v1.47.0 | Apache-2.0 |  |
| `go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp` | v1.47.0 | Apache-2.0 |  |
| `go.opentelemetry.io/otel/log` | v1.47.0 | Apache-2.0 |  |
| `go.opentelemetry.io/otel/metric` | v1.47.0 | Apache-2.0 |  |
| `go.opentelemetry.io/otel/sdk` | v1.47.0 | Apache-2.0 |  |
| `go.opentelemetry.io/otel/sdk/metric` | v1.47.0 | Apache-2.0 |  |
| `go.opentelemetry.io/otel/trace` | v1.47.0 | Apache-2.0 |  |
| `go.opentelemetry.io/proto/otlp` | v1.11.0 | Apache-2.0 |  |
| `go.uber.org/automaxprocs` | v1.6.0 | MIT |  |
| `go.yaml.in/yaml/v3` | v3.0.5 | Apache-2.0 | yes |
| `golang.org/x/image` | v0.45.0 | BSD-3-Clause |  |
| `golang.org/x/net` | v0.64.0 | BSD-3-Clause |  |
| `golang.org/x/oauth2` | v0.36.0 | BSD-3-Clause |  |
| `golang.org/x/sync` | v0.25.0 | BSD-3-Clause |  |
| `golang.org/x/sys` | v0.50.0 | BSD-3-Clause |  |
| `golang.org/x/text` | v0.44.0 | BSD-3-Clause |  |
| `google.golang.org/genproto/googleapis/api` | v0.0.0-20260928230214-8a89bd6388cc | Apache-2.0 |  |
| `google.golang.org/genproto/googleapis/rpc` | v0.0.0-20260928230214-8a89bd6388cc | Apache-2.0 |  |
| `google.golang.org/grpc` | v1.83.2 | Apache-2.0 | yes |
| `google.golang.org/protobuf` | v1.36.12 | BSD-3-Clause |  |

<!-- END GENERATED GO MODULES -->
