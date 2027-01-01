FROM golang:1.27.5-alpine3.25@sha256:8a75a689dd0c842764e6df05ff6d8a06fd2c2824f3668352f747bef28e6b39fa AS build

ENV GOTOOLCHAIN=local

WORKDIR /src
COPY go.mod go.sum ./
RUN test "$(go env GOVERSION)" = "go$(awk '$1=="go" {print $2}' go.mod)" && go mod download
COPY . .
RUN mkdir -p /out && CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags="-s -w" -o /out/linkguard ./cmd/linkguard

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/linkguard /linkguard
ENTRYPOINT ["/linkguard"]
