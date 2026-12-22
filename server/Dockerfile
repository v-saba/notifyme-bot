FROM golang:1.26-alpine AS builder

WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download

COPY . .
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/notifyme-server ./cmd/notifyme-server

FROM alpine:3.21

RUN apk add --no-cache ca-certificates && adduser -D -H -u 10001 notifyme
COPY --from=builder /out/notifyme-server /usr/local/bin/notifyme-server

USER notifyme
EXPOSE 8080

ENTRYPOINT ["/usr/local/bin/notifyme-server"]
