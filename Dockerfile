# Stage 1: Build Go server & CLI binaries
FROM golang:1.26-alpine AS go-builder
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd/ ./cmd/
COPY internal/ ./internal/
COPY pkg/ ./pkg/
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/quickdb-server ./cmd/quickdb-server && \
    CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/quickdb-cli ./cmd/quickdb-cli

# Stage 2: Minimal runtime container for QuickDB server
FROM alpine:3.21 AS server
RUN adduser -D -u 10001 quickdb && mkdir -p /var/lib/quickdb && chown -R quickdb:quickdb /var/lib/quickdb
COPY --from=go-builder /out/quickdb-server /usr/local/bin/quickdb-server
COPY --from=go-builder /out/quickdb-cli /usr/local/bin/quickdb-cli
USER quickdb
VOLUME ["/var/lib/quickdb"]
EXPOSE 7070
ENV QUICKDB_HOST=0.0.0.0 \
    QUICKDB_PORT=7070 \
    QUICKDB_DATA_DIR=/var/lib/quickdb
ENTRYPOINT ["/usr/local/bin/quickdb-server"]

# Stage 3: Build QuickDB Studio Dashboard
FROM node:22-alpine AS studio-builder
WORKDIR /dashboard
COPY dashboard/package*.json ./
RUN npm ci
COPY dashboard/ ./
RUN npm run build

# Stage 4: Serve QuickDB Studio static UI with Nginx API proxy
FROM nginx:1.27-alpine AS studio
COPY deployments/docker/nginx.conf /etc/nginx/conf.d/default.conf
COPY --from=studio-builder /dashboard/dist /usr/share/nginx/html
EXPOSE 80
