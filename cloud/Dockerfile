FROM node:22-bookworm-slim AS build
WORKDIR /app
COPY package.json package-lock.json ./
RUN --mount=type=cache,target=/root/.npm npm ci --ignore-scripts --no-audit
COPY tsconfig.json tsconfig.server.json tsconfig.web.json vite.config.ts index.html ./
COPY public ./public
COPY src ./src
RUN npm run build && chmod -R a+rX /app/dist /app/web

FROM node:22-bookworm-slim
ENV NODE_ENV=production PORT=8788
WORKDIR /app
COPY --from=build /app/package.json ./
COPY --from=build /app/dist ./dist
COPY --from=build /app/web ./web
RUN install -d -o node -g node /data && chmod -R a+rX /app/dist /app/web
USER node
EXPOSE 8788
HEALTHCHECK --interval=30s --timeout=4s --start-period=10s --retries=3 \
  CMD ["node", "-e", "fetch('http://127.0.0.1:' + (process.env.PORT || 8788) + '/readyz').then(r => process.exit(r.ok ? 0 : 1)).catch(() => process.exit(1))"]
CMD ["node", "dist/server.js"]
