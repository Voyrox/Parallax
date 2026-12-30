FROM golang:1.26.12-bookworm AS build
WORKDIR /build
ENV GOTOOLCHAIN=local
COPY go.mod go.sum ./
RUN test "$(go env GOVERSION)" = "go$(awk '$1 == "go" { sub(/\r$/, "", $2); print $2; exit }' go.mod)" \
    && go mod download
# Compile the heavy dependencies in their own layer so source edits reuse it.
RUN CGO_ENABLED=0 go build -mod=readonly -trimpath modernc.org/sqlite github.com/tetratelabs/wazero github.com/golang-jwt/jwt/v5
COPY main.go ./
COPY src ./src
COPY sdk/go ./sdk/go
ARG VERSION=dev
RUN CGO_ENABLED=0 go build -mod=readonly -trimpath -ldflags="-s -w -X github.com/Voyrox/Parallax/src/cli.version=$VERSION" -o /parallax-runtime .

FROM node:24-bookworm-slim
RUN apt-get update && apt-get install -y --no-install-recommends ca-certificates curl openssl python3 && rm -rf /var/lib/apt/lists/* \
    && mkdir -p /data /tls /trust /tokens/a /tokens/b /token \
    && touch /data/.keep /tls/.keep /trust/.keep /tokens/a/.keep /tokens/b/.keep /token/.keep \
    && chown -R node:node /data /tls /trust /tokens /token
COPY --from=build /parallax-runtime /usr/local/bin/parallax-runtime
COPY deploy/docker/bootstrap.sh /usr/local/bin/parallax-bootstrap
RUN sed -i 's/\r$//' /usr/local/bin/parallax-bootstrap \
    && chmod 755 /usr/local/bin/parallax-bootstrap
USER node
WORKDIR /data
EXPOSE 8443
ENTRYPOINT ["parallax-runtime"]
CMD ["coordinator", "--data", "/data"]
