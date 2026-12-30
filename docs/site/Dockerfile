FROM oven/bun:1.4.4-slim@sha256:1846adf22496bd711036aae8be147e57bdebbaea2e5264e3e0b5af1db187d9a4 AS build
WORKDIR /app/docs/site
COPY docs/site/package.json docs/site/bun.lock docs/site/bunfig.toml ./
RUN bun install --frozen-lockfile
COPY docs/site/ ./
RUN bun run build && bun build src/main.ts --target bun --outfile build/server.js

FROM oven/bun:1.4.4-slim@sha256:1846adf22496bd711036aae8be147e57bdebbaea2e5264e3e0b5af1db187d9a4
WORKDIR /app
COPY --from=build /app/docs/site/build/client build/client
COPY --from=build /app/docs/site/build/server.js build/server.js
ENV PORT=3000
USER bun
EXPOSE 3000
HEALTHCHECK CMD bun -e "fetch('http://localhost:3000/up').then(r=>process.exit(r.ok?0:1)).catch(()=>process.exit(1))"
CMD ["bun", "build/server.js"]
