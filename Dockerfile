# SPDX-License-Identifier: MIT
FROM golang:1.23-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY *.go ./
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/connector .

FROM scratch
COPY --from=build /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt
COPY --from=build /out/connector /connector
USER 10001:10001
ENV CONNECTOR_LISTEN_ADDR=:9001
EXPOSE 9001
ENTRYPOINT ["/connector"]
