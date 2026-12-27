ARG GO_VERSION=1.25-alpine
ARG ALPINE_VERSION=3.20
ARG GOPROXY=https://proxy.golang.org,direct

FROM golang:${GO_VERSION} AS fake-builder
ARG GOPROXY
ENV GOPROXY=${GOPROXY}

RUN apk add --no-cache git
WORKDIR /app
COPY go.mod go.sum ./
RUN go mod download

COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o fake-upstream ./scripts/iso/fake-upstream

FROM alpine:${ALPINE_VERSION}
RUN apk add --no-cache ca-certificates
COPY --from=fake-builder /app/fake-upstream /fake-upstream

EXPOSE 8090
HEALTHCHECK --interval=30s --timeout=5s --start-period=5s --retries=3 \
  CMD wget -q -T 3 -O /dev/null http://127.0.0.1:8090/healthz || exit 1

ENTRYPOINT ["/fake-upstream"]
