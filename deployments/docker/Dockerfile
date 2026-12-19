FROM golang:1.25-alpine AS builder
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/memgo ./cmd/memgo

FROM scratch
COPY --from=builder /out/memgo /memgo
EXPOSE 8080 9090
ENTRYPOINT ["/memgo"]
CMD ["start", "--role=all"]
