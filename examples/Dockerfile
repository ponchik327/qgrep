# Minimal multi-stage build of the qgrep binary. The runtime image is
# distroless: it carries only the binary, no shell, no package manager.
FROM golang:1.23-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -o /out/qgrep ./cmd/qgrep

FROM gcr.io/distroless/static:nonroot
COPY --from=build /out/qgrep /qgrep
ENTRYPOINT ["/qgrep"]
