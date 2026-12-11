# Debian rather than Alpine: sharp and @napi-rs/canvas ship native builds
# for glibc first.
FROM node:22-slim
WORKDIR /app
COPY package.json package-lock.json ./
RUN npm ci --omit=dev --no-audit --no-fund
COPY *.mjs ./
USER node
EXPOSE 8090
CMD ["node", "server.mjs"]
