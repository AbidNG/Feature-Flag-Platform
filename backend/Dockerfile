FROM golang:1.26-alpine AS builder
WORKDIR /src
COPY sdks/go ./sdks/go
COPY backend/go.mod backend/go.sum ./backend/
WORKDIR /src/backend
RUN go mod download
COPY backend ./
RUN CGO_ENABLED=0 GOOS=linux go build -o /ffp-server ./cmd/server

FROM alpine:3.21
RUN apk add --no-cache ca-certificates wget
WORKDIR /app
COPY --from=builder /ffp-server /usr/local/bin/ffp-server
EXPOSE 8080
ENTRYPOINT ["/usr/local/bin/ffp-server"]
