# syntax=docker/dockerfile:1

FROM node:22.24.0-alpine3.24 AS deps
WORKDIR /app
COPY package.json package-lock.json ./
RUN --mount=type=cache,target=/root/.npm \
    npm ci --omit=dev --no-audit --no-fund

FROM node:22.24.0-alpine3.24

RUN addgroup -S -g 10001 bridge \
    && adduser -S -u 10001 -G bridge -H -s /sbin/nologin bridge

WORKDIR /app
ENV NODE_ENV=production \
    HOME=/tmp \
    PORT=8080

COPY --from=deps --chown=bridge:bridge /app/node_modules ./node_modules
COPY --chown=bridge:bridge package.json package-lock.json ./
COPY --chown=bridge:bridge src ./src

USER 10001:10001
EXPOSE 8080

HEALTHCHECK --interval=30s --timeout=3s --start-period=5s --retries=3 \
    CMD ["node", "-e", "fetch('http://127.0.0.1:8080/healthz').then(r=>process.exit(r.ok?0:1)).catch(()=>process.exit(1))"]

CMD ["node", "src/server.js"]
