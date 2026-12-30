# syntax=docker/dockerfile:1
FROM golang:1.27-bookworm AS deps
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download

FROM deps AS build
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -o /out/ ./cmd/server ./cmd/seed ./cmd/agent

# Test image: sources plus a warm build cache, so `make test` spends its time running tests.
FROM deps AS test
COPY . .
RUN go test -count=1 -run '^$' ./... >/dev/null
CMD ["go", "test", "-count=1", "-p", "4", "./..."]

FROM gcr.io/distroless/static-debian12 AS runtime
COPY --from=build /out/ /app/
EXPOSE 8080
CMD ["/app/server"]
