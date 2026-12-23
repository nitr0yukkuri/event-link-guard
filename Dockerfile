FROM golang:1.25-alpine AS build

WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN mkdir -p /out && CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags="-s -w" -o /out/linkguard ./cmd/linkguard

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/linkguard /linkguard
ENTRYPOINT ["/linkguard"]
