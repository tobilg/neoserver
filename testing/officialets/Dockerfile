FROM golang:1.26.12-bookworm@sha256:d82c8c8dab5c865232fec0667bc1d1e7796800739ec1cac0c9ba88dd744adeb0 AS build
WORKDIR /src
COPY go.mod go.sum ./
COPY testing/officialets/controller ./testing/officialets/controller
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/officialets-controller ./testing/officialets/controller

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/officialets-controller /officialets-controller
ENTRYPOINT ["/officialets-controller"]
