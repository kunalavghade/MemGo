FROM golang:1.25-alpine AS builder
RUN apk add --no-cache ca-certificates
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
ARG BUILD_TAGS=""
RUN CGO_ENABLED=0 GOOS=linux go build -tags "${BUILD_TAGS}" -trimpath -ldflags="-s -w" -o /out/memgo ./cmd/memgo

FROM scratch
COPY --from=builder /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt
COPY --from=builder /out/memgo /memgo
EXPOSE 8080 9090
ENTRYPOINT ["/memgo"]
CMD ["start", "--role=all"]
