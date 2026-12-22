FROM golang:1.27-alpine AS builder
WORKDIR /app

RUN apk add --no-cache curl libstdc++ libgcc

COPY . .

# Download TailwindCSS and build CSS (auto-detect architecture)
RUN ARCH=$(uname -m) && \
    case "$ARCH" in \
      x86_64)        TW_ARCH="x64" ;; \
      arm64|aarch64) TW_ARCH="arm64" ;; \
      *)             TW_ARCH="x64" ;; \
    esac && \
    curl -fsSLo /usr/local/bin/tailwindcss \
      "https://github.com/tailwindlabs/tailwindcss/releases/latest/download/tailwindcss-linux-${TW_ARCH}-musl" \
    && chmod +x /usr/local/bin/tailwindcss \
    && tailwindcss -i static/css/input.css -o static/css/app.css --minify
RUN go build -o muehle .

FROM alpine:latest
WORKDIR /app
RUN apk add --no-cache su-exec && adduser -D -H app
COPY --from=builder /app/muehle /app/docker-entrypoint.sh ./
ARG PORT=8080
ENV PORT=${PORT} GIN_MODE=release
EXPOSE ${PORT}
ENTRYPOINT ["./docker-entrypoint.sh"]
CMD ["./muehle"]
