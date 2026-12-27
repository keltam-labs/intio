# La SUNAT simulada (cmd/intio-sim) como servicio, para un ambiente de pruebas.
FROM golang:1.26-alpine AS builder
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /intio-sim ./cmd/intio-sim

FROM alpine:3.22
COPY --from=builder /intio-sim /usr/local/bin/intio-sim
COPY LICENSE /LICENSE
RUN adduser -D -g '' intio && mkdir /data && chown intio /data
USER intio
EXPOSE 8090
ENTRYPOINT ["intio-sim", "-addr", ":8090"]
