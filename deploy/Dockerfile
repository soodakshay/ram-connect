# syntax=docker/dockerfile:1

# Build with the Go the development machine pins (go.mod says go 1.25.0). The binary is
# static, and the PWA is embedded in it.
FROM golang:1.25 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd ./cmd
COPY internal ./internal
COPY web ./web
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/ram-connect ./cmd/ram-connect

# Run with no shell or package manager, as a user that isn't root. The
# image carries the CA certificates for Ram's API and the map tiles.
FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/ram-connect /ram-connect
USER nonroot:nonroot
EXPOSE 8080
ENTRYPOINT ["/ram-connect"]
