# Build context is the repository root (the web types are generated from api/openapi.yaml).
FROM node:22-alpine AS deps
WORKDIR /repo/web
COPY web/package.json web/package-lock.json ./
RUN npm ci --no-audit --no-fund
COPY api/openapi.yaml /repo/api/openapi.yaml
COPY web/ ./

# make test: generated types match the spec, the app typechecks, unit tests pass.
FROM deps AS test
CMD ["sh", "-c", "npm run gen:check && npm run typecheck && npm test"]

FROM deps AS build
RUN npm run build

FROM nginx:1.29-alpine AS runtime
COPY web/nginx.conf /etc/nginx/conf.d/default.conf
COPY --from=build /repo/web/dist /usr/share/nginx/html
