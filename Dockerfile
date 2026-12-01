# Stage 1: Build Go server & CLI binaries
FROM golang:1.26-alpine AS go-builder
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd/ ./cmd/
COPY internal/ ./internal/
COPY pkg/ ./pkg/
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/sona-server ./cmd/sona-server && \
    CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/sona-cli ./cmd/sona-cli

# Stage 2: Minimal runtime container for SONA DB server
FROM alpine:3.21 AS server
RUN adduser -D -u 10001 sonadb && mkdir -p /var/lib/sonadb && chown -R sonadb:sonadb /var/lib/sonadb
COPY --from=go-builder /out/sona-server /usr/local/bin/sona-server
COPY --from=go-builder /out/sona-cli /usr/local/bin/sona-cli
USER sonadb
VOLUME ["/var/lib/sonadb"]
EXPOSE 7070
ENV SONA_HOST=0.0.0.0 \
    SONA_PORT=7070 \
    SONA_DATA_DIR=/var/lib/sonadb
ENTRYPOINT ["/usr/local/bin/sona-server"]

# Stage 3: Build SONA Studio Dashboard
FROM node:22-alpine AS studio-builder
WORKDIR /dashboard
COPY dashboard/package*.json ./
RUN npm ci
COPY dashboard/ ./
RUN npm run build

# Stage 4: Serve SONA Studio static UI with Nginx API proxy
FROM nginx:1.27-alpine AS studio
COPY deployments/docker/nginx.conf /etc/nginx/conf.d/default.conf
COPY --from=studio-builder /dashboard/dist /usr/share/nginx/html
EXPOSE 80
