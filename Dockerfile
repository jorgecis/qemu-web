# Stage 1: Build Frontend
FROM node:20 AS frontend-builder
WORKDIR /app/frontend
COPY frontend/package*.json ./
RUN npm install
COPY frontend/ .
RUN npm run build

# Stage 2: Build Backend
FROM golang:1.22 AS backend-builder
WORKDIR /app/backend
COPY backend/go.* ./
RUN go mod download
COPY backend/ .
RUN CGO_ENABLED=1 GOOS=linux go build -o server .

# Stage 3: Runtime
FROM debian:bookworm-slim

# Install Runtime Dependencies
# qemu-system-arm for ARM (OpenBMC) emulation
# nginx for serving frontend
# ca-certificates for standard operation
RUN apt-get update && apt-get install -y \
    nginx \
    qemu-system-arm \
    qemu-utils \
    ca-certificates \
    && rm -rf /var/lib/apt/lists/*

# Setup Nginx
COPY nginx/nginx.conf /etc/nginx/nginx.conf
COPY --from=frontend-builder /app/frontend/out /var/www/html

# Setup Backend
WORKDIR /app/server
COPY --from=backend-builder /app/backend/server .
RUN mkdir -p uploads

# Expose Port
EXPOSE 80

# Start Script
COPY scripts/start.sh /app/start.sh
RUN chmod +x /app/start.sh

CMD ["/app/start.sh"]
