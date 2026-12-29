FROM golang:1.26-alpine AS build
ARG GOPROXY=https://proxy.golang.org,direct
ARG VERSION=0.1.0-dev
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd ./cmd
COPY internal ./internal
RUN CGO_ENABLED=0 go build -mod=readonly -trimpath -ldflags="-s -w -X main.version=$VERSION" -o /out/groundwire ./cmd/groundwire

FROM scratch
COPY --from=build /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt
COPY --from=build /out/groundwire /groundwire
USER 65532:65532
ENV GW_LISTEN=0.0.0.0:8080
EXPOSE 8080
ENTRYPOINT ["/groundwire"]
CMD ["serve"]
